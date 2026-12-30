"""Exercise single-page listing, stopping and removal through one client."""

import json
from collections import UserString
from concurrent.futures import ThreadPoolExecutor
from dataclasses import FrozenInstanceError
from enum import Enum
from io import BytesIO
from threading import Event
from typing import Any
from unittest.mock import MagicMock
from urllib.parse import parse_qs, urlsplit

import pytest
from urllib3 import HTTPResponse

import remote_agent
from remote_agent import (
    AgentError,
    Client,
    ConfigurationError,
    ProtocolError,
    TransportError,
)

_NOW = "2026-12-01T00:00:00Z"
_PROCESS = {
    "id": "p",
    "state": "accepted",
    "accepted_at": _NOW,
    "argv": ["example"],
    "capture": {"stdout": "discard", "stderr": "discard"},
    "labels": {},
    "grace_seconds": 1,
    "leftover_children": "stop",
    "leftover_children_stopped": 0,
}
_STOP = {"requested_at": _NOW, "reason": "client", "forced": False}


def _reply(body: object, status: int = 200) -> HTTPResponse:
    data = body if isinstance(body, bytes) else json.dumps(body).encode()
    return HTTPResponse(body=BytesIO(data), status=status, preload_content=False)


def test_page_with_bad_capture(client: Client, send: MagicMock) -> None:
    """A bad file cannot hide later matches or the continuation."""
    bad = {**_PROCESS, "id": "c", "capture": {}, "stderr": {"size": 2}}
    send.return_value = _reply({"processes": [bad, _PROCESS], "next": "q"})
    page = client.processes.list(after="b")
    send.assert_called_once()
    assert [item.id for item in page.processes] == ["c", "p"] and page.next == "q"
    assert isinstance(page.processes[0].stdout, remote_agent.InvalidOutput)
    assert page.processes[0].stderr == remote_agent.CapturedOutput(size=2)


def test_stop_with_bad_capture(client: Client, send: MagicMock) -> None:
    """Keep the stop acknowledgement even when stderr has no valid size."""
    send.return_value = _reply(
        {**_PROCESS, "capture": {}, "stdout": {"size": 3}, "stderr": {}, "stop": _STOP},
        202,
    )
    result = client.processes.stop("p")
    send.assert_called_once()
    assert result.stop and result.stop.reason == "client"
    assert result.stdout == remote_agent.CapturedOutput(size=3)
    assert isinstance(result.stderr, remote_agent.InvalidOutput)


def test_filtered_page(client: Client, send: MagicMock) -> None:
    """Filtered gaps can advance the cursor even without a matching process."""
    labels = {"name +": "Δ=a&b#%", "empty": ""}
    send.return_value = _reply({"processes": [], "next": "q", "future": 1})
    page = client.processes.list(
        state="accepted", labels=labels, limit=1000, after="a/?&+"
    )
    assert page == remote_agent.ProcessPage(processes=(), next="q")
    with pytest.raises(FrozenInstanceError):
        page.next = None  # type: ignore[misc]
    send.assert_called_once()
    method, url = send.call_args.args
    assert method == "GET" and urlsplit(url).path == "/v1/processes"
    assert parse_qs(urlsplit(url).query) == {
        "limit": ["1000"],
        "after": ["a/?&+"],
        "state": ["accepted"],
        "label": ["name +=Δ=a&b#%", "empty="],
    }


def test_string_enum_filters(client: Client, send: MagicMock) -> None:
    """Use the same strings for query filters as for JSON submission."""

    class Option(str, Enum):  # noqa: UP042 - StrEnum hides the formatting bug.
        job = "job"
        task = "task"
        state = "running"
        position = "p"

    send.return_value = _reply({"processes": []})
    client.processes.list(
        state=Option.state,  # type: ignore[arg-type]
        labels={Option.job: Option.task},
        after=Option.position,
    )
    assert parse_qs(urlsplit(send.call_args.args[1]).query) == {
        "label": ["job=task"],
        "state": ["running"],
        "after": ["p"],
        "limit": ["100"],
    }


@pytest.mark.parametrize("position", ["p", "z", None])
def test_page(client: Client, send: MagicMock, position: str | None) -> None:
    """A continuation can equal or follow the last matching ID."""
    data: dict[str, object] = {"processes": [_PROCESS]}
    if position:
        data["next"] = position
    send.return_value = _reply(data)
    page = client.processes.list()
    assert isinstance(page.processes, tuple)
    assert [item.id for item in page.processes] == ["p"]
    assert page.next == position
    assert send.call_args.args == ("GET", "/v1/processes?limit=100")


@pytest.mark.parametrize(
    "options",
    [
        {"state": ""},
        {"state": "exited"},
        {"state": 1},
        {"state": UserString("running")},
        {"limit": True},
        {"limit": 0},
        {"limit": 1001},
        {"limit": 1.5},
        {"labels": []},
        {"labels": {"": "v"}},
        {"labels": {"a=b": ""}},
        {"labels": {1: ""}},
        {"labels": {"a": 2}},
        {"labels": {"a": "\ud800"}},
        {"after": ""},
        {"after": 3},
        {"after": "\ud800"},
    ],
)
def test_invalid_filter(
    client: Client, send: MagicMock, options: dict[str, Any]
) -> None:
    """Never silently drop a bad filter or send a partial query."""
    with pytest.raises(ConfigurationError):
        client.processes.list(**options)
    send.assert_not_called()


@pytest.mark.parametrize(
    "body",
    [
        {},
        {"processes": {}},
        {"processes": [None]},
        {"processes": [{}]},
        {"processes": [], "next": None},
        {"processes": [], "next": ""},
        {"processes": [], "next": "a"},
        {"processes": [], "next": "b"},
        {"processes": [_PROCESS], "next": "o"},
        {"processes": [{**_PROCESS, "id": "b"}]},
        {"processes": [_PROCESS, _PROCESS]},
        {"processes": [_PROCESS, {**_PROCESS, "id": "d"}]},
    ],
)
def test_invalid_page(client: Client, send: MagicMock, body: object) -> None:
    """Reject invalid records, out-of-order results and stalled continuations."""
    send.return_value = _reply(body)
    with pytest.raises(ProtocolError):
        client.processes.list(after="b")


def test_page_bounds(
    client: Client, send: MagicMock, monkeypatch: pytest.MonkeyPatch
) -> None:
    """Only a singleton may exceed the normal budget, including framing."""
    pair = json.dumps({"processes": [_PROCESS, {**_PROCESS, "id": "q"}]}).encode()
    single = json.dumps({"processes": [_PROCESS]}).encode()
    send.return_value = _reply(pair)
    with pytest.raises(ProtocolError):
        client.processes.list(limit=1)

    normal, maximum = len(pair), 2 * len(pair)
    monkeypatch.setattr("remote_agent._transport._MAX_JSON", normal)
    monkeypatch.setattr("remote_agent._transport._MAX_PROCESS", maximum)
    for page, budget, count in ((pair, normal, 2), (single, maximum, 1)):
        send.return_value = _reply(page.ljust(budget))
        assert len(client.processes.list().processes) == count
        send.return_value = _reply(page.ljust(budget + 1))
        with pytest.raises(ProtocolError):
            client.processes.list()


@pytest.mark.parametrize("status", [200, 202])
def test_exit_during_stop(client: Client, send: MagicMock, status: int) -> None:
    """Natural exit can precede a stop or race its acknowledgement."""
    data = {
        **_PROCESS,
        "id": "a/?",
        "state": "finished",
        "outcome": "exited",
        "exit_code": 3,
        "finished_at": _NOW,
    }
    if status == 202:
        data["stop"] = _STOP
    send.return_value = _reply(data, status)
    result = client.processes.stop("a/?")
    assert result.outcome == "exited" and result.exit_code == 3
    assert (result.stop is not None) == (status == 202)
    send.assert_called_once()
    assert send.call_args.args == ("POST", "/v1/processes/a%2F%3F/stop")
    assert send.call_args.kwargs["headers"] == {"Content-Type": "application/json"}
    assert send.call_args.kwargs["body"] == b"{}"


def test_stop_during_wait(client: Client, send: MagicMock) -> None:
    """Inspection and stop must finish while the wait reply is still pending."""
    waiting = Event()
    release = Event()

    def reply(method: str, path: str, **kwargs: object) -> HTTPResponse:
        if path == "/v1/agent":
            return _reply({"version": "1", "os": "linux", "arch": "arm64"})
        if method == "POST":
            return _reply({**_PROCESS, "stop": _STOP}, 202)
        waiting.set()
        assert release.wait(timeout=5), "inspection or stop blocked behind wait"
        return _reply(_PROCESS)

    send.side_effect = reply
    with ThreadPoolExecutor(max_workers=1) as executor:
        wait = executor.submit(client.processes.wait, "p")
        try:
            assert waiting.wait(timeout=5)
            assert client.inspect().version == "1"
            assert client.processes.stop("p").stop
        finally:
            release.set()
        assert wait.result(timeout=5).stop is None


def test_remove(client: Client, send: MagicMock) -> None:
    """Delete exactly one record with no request body."""
    send.return_value = _reply(b"", 204)
    client.processes.remove("a/?")
    send.assert_called_once()
    assert send.call_args.args == ("DELETE", "/v1/processes/a%2F%3F")
    assert send.call_args.kwargs["body"] is None


@pytest.mark.parametrize(
    ("status", "code"),
    [
        (409, "cleanup_unconfirmed"),
        (409, "process_record_unresolved"),
        (409, "process_not_finished"),
        (404, "process_not_found"),
    ],
)
def test_removal_refused(
    client: Client, send: MagicMock, status: int, code: str
) -> None:
    """Keep the reason a record could not be removed."""
    send.return_value = _reply({"error": {"code": code, "message": "detail"}}, status)
    with pytest.raises(AgentError) as error:
        client.processes.remove("p")
    assert error.value.args == (status, code, "detail")


@pytest.mark.parametrize(
    ("operation", "status", "body"),
    [
        ("list", 201, {"processes": []}),
        ("stop", 201, _PROCESS),
        ("stop", 200, {**_PROCESS, "stop": _STOP}),
        ("stop", 202, _PROCESS),
        (
            "stop",
            202,
            {
                **_PROCESS,
                "state": "finished",
                "outcome": "exited",
                "finished_at": _NOW,
                "exit_code": 0,
            },
        ),
        ("stop", 202, {**_PROCESS, "id": "other", "stop": _STOP}),
        ("remove", 200, {}),
        ("remove", 204, b"{}"),
    ],
)
def test_unexpected_response(
    client: Client, send: MagicMock, operation: str, status: int, body: object
) -> None:
    """Require operation-specific status, identity and empty deletion replies."""
    send.return_value = _reply(body, status)
    with pytest.raises(ProtocolError):
        if operation == "list":
            client.processes.list()
        else:
            getattr(client.processes, operation)("p")


@pytest.mark.parametrize("operation", ["stop", "remove"])
def test_lost_response(client: Client, send: MagicMock, operation: str) -> None:
    """Avoid repeating a mutation after a lost reply."""
    send.side_effect = ConnectionResetError
    with pytest.raises(TransportError):
        getattr(client.processes, operation)("p")
    send.assert_called_once()
    assert send.call_args.kwargs["retries"] is False
    assert send.call_args.kwargs["redirect"] is False
