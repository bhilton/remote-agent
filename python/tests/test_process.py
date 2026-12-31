"""Exercise process snapshots independently of the transport."""

from base64 import b64encode
from dataclasses import FrozenInstanceError

import pytest

import remote_agent
from remote_agent import CapturedOutput, ProtocolError
from remote_agent._process import decode_process

_NOW = "2026-12-23T10:00:00.123456789Z"
_ACCEPTED: dict[str, object] = {
    "id": "tracked",
    "state": "accepted",
    "accepted_at": _NOW,
    "argv": ["run"],
    "labels": {},
    "capture": {},
    "stdout": {"size": 0},
    "stderr": {"size": 0},
    "grace_seconds": 0,
    "leftover_children": "stop",
    "leftover_children_stopped": 0,
}
_FINISHED = {**_ACCEPTED, "state": "finished", "finished_at": _NOW}
_STOP = {"reason": "client", "requested_at": _NOW, "forced": False}


def test_snapshot() -> None:
    """Escalation during leftover cleanup preserves the command's exit code."""
    argv = ["run", "", "private"]
    labels = {"private": "value"}
    reply = {
        **_FINISHED,
        "request_id": "original",
        "started_at": _NOW,
        "pid": 10,
        "argv": argv,
        "labels": labels,
        "cwd": "/work",
        "timeout_seconds": 5,
        "outcome": "exited",
        "exit_code": 2**32 - 1,
        "cleanup": "unconfirmed",
        "stop": {**_STOP, "forced": True, "extra": True},
        "leftover_children_stopped": 2,
        "extra": 1,
    }
    result = decode_process(reply, include_output=False)
    argv.clear()
    labels.clear()
    assert result.argv == ("run", "", "private")
    assert result.labels == {"private": "value"}
    assert result.stop and result.stop.reason == "client" and result.stop.forced
    assert result.leftover_children_stopped == 2
    assert result.outcome == "exited" and result.exit_code == 2**32 - 1
    assert result.cleanup == "unconfirmed"
    assert result.timeout_seconds == 5 and result.cwd == "/work"
    assert result.started_at == _NOW and result.pid == 10
    assert isinstance(result.stdout, CapturedOutput)
    assert result.stdout.data is None and result.stdout.more is None
    assert "private" not in repr(result)
    with pytest.raises(TypeError):
        result.labels["other"] = ""  # type: ignore[index]
    with pytest.raises(FrozenInstanceError):
        result.state = "running"  # type: ignore[misc]


@pytest.mark.parametrize(
    "fields",
    [
        {"outcome": "interrupted", "interrupt_reason": "runner_lost"},
        {"outcome": "interrupted", "interrupt_reason": "future"},
        {"outcome": "future"},
        {"outcome": "start_failed", "detail": "private"},
        {"outcome": "stopped", "stop": _STOP},
        {"outcome": "timed_out", "stop": {**_STOP, "reason": "timeout"}},
        {"outcome": "exited", "exit_code": 1},
    ],
)
def test_without_start(fields: dict[str, object]) -> None:
    """A start event may be missing even when the outcome was recorded."""
    result = decode_process(_FINISHED | fields, include_output=False)
    assert result.started_at is None and result.pid is None
    assert result.outcome == fields["outcome"]
    assert result.interrupt_reason == fields.get("interrupt_reason")
    assert result.detail == fields.get("detail")
    assert "private" not in repr(result)


def test_runner_wait_failure() -> None:
    """The runner can record an interruption without a recovery verdict."""
    reply = {
        **_FINISHED,
        "started_at": _NOW,
        "pid": 10,
        "outcome": "interrupted",
        "detail": "waiting for the command failed: no child processes",
    }
    result = decode_process(reply, include_output=False)
    assert result.outcome == "interrupted" and result.interrupt_reason is None
    assert result.detail == reply["detail"] and result.exit_code is None
    assert result.started_at == _NOW and result.pid == 10


@pytest.mark.parametrize("size", [0, 256, 65536, 65537])
def test_inline(size: int) -> None:
    """Distinguish empty prefixes, full streams and truncated merged output."""
    data = (bytes(range(256)) * 256)[:size]
    output = {"data": b64encode(data).decode(), "size": size, "more": size > len(data)}
    reply = {**_ACCEPTED, "capture": {"stderr": "stdout"}, "stdout": output}
    del reply["stderr"]
    result = decode_process(reply, include_output=True)
    assert result.stderr is None
    assert isinstance(result.stdout, CapturedOutput)
    assert result.stdout.data == data
    assert result.stdout.size == size and result.stdout.more is output["more"]
    assert "data=" not in repr(result.stdout)


def test_discard() -> None:
    """Discarded streams have no output object, even when output was requested."""
    reply = dict(_ACCEPTED)
    for key in ("argv", "stdout", "stderr"):
        del reply[key]
    reply.update(
        script_file="/script", capture={"stdout": "discard", "stderr": "discard"}
    )
    result = decode_process(reply, include_output=True)
    assert result.stdout is None and result.stderr is None
    assert result.argv is None and result.script_file == "/script"


@pytest.mark.parametrize("name", ["stdout", "stderr"])
@pytest.mark.parametrize(
    "output",
    [
        {"size": 0},
        {"size": 0, "data": ""},
        {"size": 0, "more": False},
        {"size": 0, "data": "", "more": 0},
        {"size": 0, "data": "", "more": True},
        {"size": 0, "data": "!", "more": False},
        {"size": 0, "data": None, "more": False},
        {"size": 0, "data": "YQ==", "more": False},
        {"size": 3, "data": "!!!!", "more": False},
        {"size": 3, "data": "éabc", "more": False},
        {"size": 3, "data": "private" * 100, "more": False},
        {"size": 2, "data": "YQ==", "more": True},
        # One and two decoded bytes have the same encoded width.
        {"size": 2, "data": "YQ==", "more": False},
        {"size": 65537, "data": b64encode(bytes(65536)).decode(), "more": False},
        {"size": 65537, "data": b64encode(bytes(65537)).decode(), "more": False},
    ],
)
def test_invalid_prefix(name: str, output: dict[str, object]) -> None:
    """Only size remains trustworthy when the prefix is invalid."""
    good = {"size": 1, "data": "YQ==", "more": False}
    reply = {
        **_FINISHED,
        "outcome": "exited",
        "exit_code": 7,
        "cleanup": "unconfirmed",
        "stdout": good,
        "stderr": good,
    }
    reply[name] = output
    result = decode_process(reply, include_output=True)
    assert result.outcome == "exited" and result.exit_code == 7
    assert result.cleanup == "unconfirmed"
    bad, sibling = (
        (result.stdout, result.stderr)
        if name == "stdout"
        else (result.stderr, result.stdout)
    )
    assert sibling == CapturedOutput(size=1, data=b"a", more=False)
    assert isinstance(bad, remote_agent.InvalidOutput)
    assert bad.size == output["size"]
    assert name in bad.reason and len(bad.reason) < 100
    assert "private" not in repr(bad)
    assert not hasattr(bad, "data") and not hasattr(bad, "more")
    with pytest.raises(FrozenInstanceError):
        bad.size = None  # type: ignore[misc]


@pytest.mark.parametrize("name", ["stdout", "stderr"])
@pytest.mark.parametrize(
    ("output", "size"),
    [
        (None, None),
        ([], None),
        ({}, None),
        ({"size": None}, None),
        ({"size": -1}, None),
        ({"size": True}, None),
        ({"size": 1.0}, None),
        ({"size": "1"}, None),
        ({"size": 2**63}, None),
        ({"size": 0, "data": "", "more": False}, 0),
        ({"size": 1, "data": "YQ=="}, 1),
        ({"size": 2**63 - 1, "more": True}, 2**63 - 1),
    ],
)
def test_invalid_observation(name: str, output: object, size: int | None) -> None:
    """A bad size or unsolicited prefix affects only its own file."""
    result = decode_process({**_ACCEPTED, name: output}, include_output=False)
    bad, sibling = (
        (result.stdout, result.stderr)
        if name == "stdout"
        else (result.stderr, result.stdout)
    )
    assert sibling == CapturedOutput(size=0)
    assert isinstance(bad, remote_agent.InvalidOutput)
    assert name in bad.reason and bad.size == size


@pytest.mark.parametrize("missing", ["stdout", "stderr"])
def test_both_invalid(missing: str) -> None:
    """Missing and incomplete captures leave the interruption verdict intact."""
    reply = {**_FINISHED, "outcome": "interrupted", "interrupt_reason": "runner_lost"}
    del reply[missing]
    result = decode_process(reply, include_output=True)
    assert result.outcome == "interrupted" and result.interrupt_reason == "runner_lost"
    for name, stream in (("stdout", result.stdout), ("stderr", result.stderr)):
        assert isinstance(stream, remote_agent.InvalidOutput)
        assert name in stream.reason
        assert stream.size == (None if name == missing else 0)


@pytest.mark.parametrize(
    ("fields", "error"),
    [
        ({"state": "finished", "stderr": None}, "missing outcome"),
        ({"capture": {"stdout": "discard"}, "stderr": None}, "unexpected stdout"),
        ({"capture": {"stderr": "stdout"}, "stdout": None}, "unexpected stderr"),
        ({"capture": {"stderr": "discard"}, "stdout": None}, "unexpected stderr"),
    ],
)
def test_invalid_snapshot_with_bad_output(
    fields: dict[str, object], error: str
) -> None:
    """A malformed file cannot excuse a lifecycle or capture contradiction."""
    with pytest.raises(ProtocolError, match=error):
        decode_process(_ACCEPTED | fields, include_output=False)


@pytest.mark.parametrize(
    "fields",
    [
        {"id": ""},
        {"request_id": None},
        {"state": "future"},
        {"state": "finished"},
        {"state": "running"},
        {"accepted_at": "2026-02-30T00:00:00Z"},
        {"labels": {"a": 1}},
        {"labels": {"a=b": ""}},
        {"argv": ["run", False]},
        {"script_file": "/script"},
        {"grace_seconds": True},
        {"timeout_seconds": 0},
        {"leftover_children": "other"},
        {"leftover_children_stopped": -1},
        {"capture": {"stderr": "invalid"}},
        {"capture": {"stdout": "discard"}},
        {"stop": {**_STOP, "forced": 0}},
        {"stop": {**_STOP, "reason": "other"}},
        {"stop": {**_STOP, "requested_at": "yesterday"}},
        {"cleanup": "confirmed"},
        {"outcome": "future"},
        {"exit_code": 0},
        {**_FINISHED, "outcome": "exited"},
        {**_FINISHED, "outcome": "interrupted", "interrupt_reason": None},
        {**_FINISHED, "outcome": "interrupted", "interrupt_reason": ""},
        {**_FINISHED, "outcome": "exited", "exit_code": True},
        {**_FINISHED, "outcome": "start_failed", "cleanup": "other"},
        {**_FINISHED, "outcome": "start_failed", "detail": "é" * 32769},
        {
            **_FINISHED,
            "outcome": "exited",
            "exit_code": 0,
            "interrupt_reason": "reboot",
        },
    ],
)
def test_invalid_fields(fields: dict[str, object]) -> None:
    """Known fields must match their types and the process state."""
    with pytest.raises(ProtocolError):
        decode_process(_ACCEPTED | fields, include_output=False)
