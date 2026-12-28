"""Exercise process snapshots independently of the transport."""

from base64 import b64encode
from dataclasses import FrozenInstanceError

import pytest

from remote_agent import ProtocolError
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
    """A late stop and unresolved cleanup leave the exit status intact."""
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
        "stop": {**_STOP, "extra": True},
        "extra": 1,
    }
    result = decode_process(reply, include_output=False)
    argv.clear()
    labels.clear()
    assert result.argv == ("run", "", "private")
    assert result.labels == {"private": "value"}
    assert result.stop and result.stop.reason == "client" and not result.stop.forced
    assert result.outcome == "exited" and result.exit_code == 2**32 - 1
    assert result.cleanup == "unconfirmed"
    assert result.timeout_seconds == 5 and result.cwd == "/work"
    assert result.started_at == _NOW and result.pid == 10
    assert result.stdout and result.stdout.data is None and result.stdout.more is None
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
    assert result.stdout and result.stdout.data == data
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
        {"size": 2, "data": "YQ==", "more": True},
        {"size": 65537, "data": b64encode(bytes(65536)).decode(), "more": False},
        {"size": 65537, "data": b64encode(bytes(65537)).decode(), "more": False},
    ],
)
def test_invalid_prefix(output: object) -> None:
    """Do not let inconsistent prefixes establish a resume offset."""
    empty = {"size": 0, "data": "", "more": False}
    with pytest.raises(ProtocolError):
        decode_process(
            {**_ACCEPTED, "stdout": output, "stderr": empty}, include_output=True
        )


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
        {"stdout": {"size": -1}},
        {"stderr": {"size": 0, "data": "", "more": False}},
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
