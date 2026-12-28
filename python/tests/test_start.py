"""Request construction and replay without a connection."""

import json
from dataclasses import FrozenInstanceError
from typing import Any
from uuid import UUID

import pytest

from remote_agent._start import Capture, StartRequest, new_request_id
from remote_agent.errors import ConfigurationError


def test_new_request_id() -> None:
    first = new_request_id()
    assert UUID(first).version == 4
    assert first != new_request_id()


def test_replay_preserves_inputs() -> None:
    argv = ["program", "", "private argument"]
    env = {"NAME": "private value"}
    labels = {"task": "private label"}
    options = Capture(stderr="stdout")
    request = StartRequest(
        request_id="é" * 64,
        expected_instance_id="inspected",
        argv=argv,
        env=env,
        labels=labels,
        cwd=r"C:\work",
        capture=options,
        timeout_seconds=315360000,
        grace_seconds=0,
        leftover_children="keep",
    )
    original = request._encoded
    assert ("é" * 64).encode() in original
    assert json.loads(original) == {
        "request_id": request.request_id,
        "expected_instance_id": "inspected",
        "argv": argv,
        "cwd": r"C:\work",
        "env": env,
        "labels": labels,
        "capture": {"stdout": "file", "stderr": "stdout"},
        "timeout_seconds": 315360000,
        "grace_seconds": 0,
        "leftover_children": "keep",
    }
    argv.clear()
    env.clear()
    labels.clear()
    assert request.argv == ("program", "", "private argument")
    assert request.env == {"NAME": "private value"}
    assert request.labels == {"task": "private label"}
    with pytest.raises(TypeError):
        request.env["NAME"] = "changed"  # type: ignore[index]
    with pytest.raises(TypeError):
        request.labels["task"] = "changed"  # type: ignore[index]
    with pytest.raises(FrozenInstanceError):
        request.expected_instance_id = "replacement"  # type: ignore[misc]
    with pytest.raises(FrozenInstanceError):
        options.stderr = "discard"  # type: ignore[misc]
    assert request._encoded == original
    assert "private" not in repr(request)


def test_script_omits_unspecified_fields() -> None:
    request = StartRequest(
        request_id="id", expected_instance_id="instance", script="private script"
    )
    assert json.loads(request._encoded) == {
        "request_id": "id",
        "expected_instance_id": "instance",
        "script": "private script",
    }
    assert "private" not in repr(request)


def test_tuple_and_other_limits() -> None:
    request = StartRequest(
        request_id="id",
        expected_instance_id="instance",
        argv=("program",),
        timeout_seconds=1,
        grace_seconds=86400,
        capture=Capture(stdout="discard"),
        leftover_children="stop",
    )
    body = json.loads(request._encoded)
    assert body["argv"] == ["program"]
    assert body["capture"] == {"stdout": "discard", "stderr": "file"}
    assert body["timeout_seconds"] == 1 and body["grace_seconds"] == 86400
    assert body["leftover_children"] == "stop"


@pytest.mark.parametrize(
    "invalid",
    [{"request_id": value} for value in ("", None, 1, "é" * 64 + "a", "\ud800")]
    + [{"expected_instance_id": value} for value in ("", None, 1, "\udfff")]
    + [{"argv": value} for value in (None, [], [""], [1], ["a\0"], "a", b"a", {"a"})]
    + [{"argv": None, "script": value} for value in ("", 1, "a\0", "\ud800")]
    + [{"timeout_seconds": value} for value in (0, 315360001, True, 1.0)]
    + [{"grace_seconds": value} for value in (-1, 86401, False, "0")]
    + [
        {"script": "also"},
        {"cwd": ""},
        {"cwd": "a\0"},
        {"cwd": 1},
        {"env": [("a", "b")]},
        {"env": {"a=": "b"}},
        {"env": {"": "b"}},
        {"env": {"a\0": "b"}},
        {"env": {"a": "b\0"}},
        {"labels": {"": ""}},
        {"labels": {"a=b": ""}},
        {"labels": {1: ""}},
        {"labels": {"key": 1}},
        {"labels": {"key": "\ud800"}},
        {"capture": {"stdout": "file"}},
        {"leftover_children": "unknown"},
        {"leftover_children": []},
    ],
)
def test_invalid_request(invalid: dict[str, Any]) -> None:
    fields: dict[str, Any] = {
        "request_id": "id",
        "expected_instance_id": "instance",
        "argv": ["program"],
    }
    with pytest.raises(ConfigurationError):
        StartRequest(**(fields | invalid))


@pytest.mark.parametrize("invalid", [{"stdout": "stdout"}, {"stderr": []}])
def test_invalid_capture(invalid: dict[str, Any]) -> None:
    with pytest.raises(ConfigurationError):
        Capture(**invalid)


def test_size_includes_json_escaping() -> None:
    def request(script: str) -> StartRequest:
        return StartRequest(request_id="r", expected_instance_id="i", script=script)

    limit = 16 * 1024 * 1024
    script = "x" * (limit - len(request("\n")._encoded))
    assert len(request(script + "\n")._encoded) == limit
    with pytest.raises(ConfigurationError):
        request(script + "\nx")
