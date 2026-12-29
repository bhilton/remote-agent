"""Exercise log group boundaries, file identity and baseline completeness."""

import json
import pickle
from collections.abc import Iterator, Sequence
from typing import cast
from unittest.mock import MagicMock, patch

import pytest
from conftest import http_response
from urllib3 import HTTPResponse

from remote_agent import (
    AgentConnectionError,
    AgentTimeoutError,
    Client,
    ConfigurationError,
    IncompleteBaselineError,
    LogBaseline,
    LogBatch,
    LogData,
    LogError,
    LogFound,
    LogLost,
    LogRemoved,
    LogRenamed,
    LogRotated,
    LogTruncated,
    ProtocolError,
    StreamCancelledError,
    TransientTransportError,
)

_MEDIA = "application/vnd.remote-agent.follow"


def _response(body: bytes, *, abort: bool = False) -> HTTPResponse:
    wire = f"{len(body):x}\r\n".encode() + body + b"\r\n" if body else b""
    if not abort:
        wire += b"0\r\n\r\n"
    return http_response(
        200, wire, f"Content-Type: {_MEDIA}\r\nTransfer-Encoding: chunked", method="GET"
    )


def _frame(event: str, **fields: object) -> bytes:
    return json.dumps(dict(event=event, **fields)).encode() + b"\n"


_FOUND = _frame("found", file=1, path="/a", offset=0)
_DATA = _frame("data", file=1, offset=0, len=2) + b"\xff\n"
_ERROR = _frame("error", file=1, path="/a", message="read failed")
_END = _frame("cursor", cursor="next")


def test_collect(client: Client, send: MagicMock) -> None:
    """Maintain positions by number through failed reads and path changes."""
    send.return_value = _response(
        _FOUND
        + _ERROR
        + _END
        + _frame("future", len=2)
        + b"\x00\n"
        + _END
        + _frame("renamed", file=1, path="/b")
        + _DATA
        + _frame("truncated", file=1)
        + _DATA
        + _frame("found", file=2, path="/b", offset=9)
        + _frame("removed", file=2, offset=9)
        + _frame("rotated", file=1, offset=2)
        + _frame("lost", path="/c", offset=5)
        + _END
    )
    with client.logs.collect(["/a +", "/b*"], cursor="+#%", read_timeout=0.5) as stream:
        send.assert_called_once()
        assert send.call_args.args == (
            "GET",
            "/v1/follow?path=%2Fa%20%2B&path=%2Fb%2A&once=true&cursor=%2B%23%25",
        )
        assert send.call_args.kwargs["timeout"].read_timeout == 0.5
        assert send.call_args.kwargs["headers"] == {
            "Connection": "close",
            "Accept": _MEDIA,
        }
        assert list(stream) == [
            LogBatch((LogFound(1, "/a", 0), LogError("read failed", "/a", 1)), "next"),
            LogBatch((), "next"),
            LogBatch(
                (
                    LogRenamed(1, "/b"),
                    LogData(1, 0, b"\xff\n", "/b"),
                    LogTruncated(1),
                    LogData(1, 0, b"\xff\n", "/b"),
                    LogFound(2, "/b", 9),
                    LogRemoved(2, 9),
                    LogRotated(1, 2),
                    LogLost("/c", 5),
                ),
                "next",
            ),
        ]
    assert send.return_value.closed


@pytest.mark.parametrize(
    "bad",
    [
        _FOUND,
        _frame("future"),
        b"{",
        _DATA,
        _FOUND + _DATA[:-1],
        _FOUND + _FOUND + _END,
        _FOUND + _frame("removed", file=1, offset=0) + _FOUND + _END,
        _FOUND + _frame("rotated", file=1, offset=0) + _DATA + _END,
        _FOUND + _frame("removed", file=1, offset=1) + _END,
        _FOUND + _DATA + _END.replace(b"next", b""),
        _FOUND + _DATA + _DATA + _END,
        _frame("found", file=True, path="/a", offset=0) + _END,
        _frame("found", file=0, path="/a", offset=0) + _END,
        _frame("found", file=1, path="\ud800", offset=0) + _END,
        _frame("found", file=1, path="/a", offset=42) + _END,
        _frame("error", message="\ud800") + _END,
        _ERROR + _END,
        _frame("cursor", cursor="\ud800"),
        _frame("cursor", cursor="x", len=1) + b"x",
        _frame("cursor", cursor="x", file=2),
        _FOUND + _frame("truncated", file=1, offset=9) + _END,
        _frame("future", len=0) + _END,
        _frame("future", len=65537) + bytes(65537) + _END,
        _FOUND + _frame("data", file=1, offset=0, len=False) + _END,
    ],
)
def test_invalid_group(client: Client, send: MagicMock, bad: bytes) -> None:
    """Reject even an unknown trailing frame if its cursor is missing."""
    send.return_value = _response(_END + bad)
    with client.logs.collect(["/a"]) as stream:
        assert next(stream) == LogBatch((), "next")
        with pytest.raises(ProtocolError):
            next(stream)
        assert list(stream) == []
    assert send.return_value.closed


def test_resume_offset_limit(client: Client, send: MagicMock) -> None:
    """The starting and ending positions must both fit signed int64."""
    limit = 2**63 - 1
    for offset in (limit, limit + 1):
        send.return_value = _response(
            _frame("found", file=1, path="/a", offset=offset)
            + _END
            + _frame("data", file=1, offset=offset, len=1)
            + b"x"
            + _END
        )
        with client.logs.collect(["/a"], cursor="saved") as stream:
            if offset == limit:
                assert next(stream).events == (LogFound(1, "/a", limit),)
            with pytest.raises(ProtocolError):
                next(stream)


@pytest.mark.parametrize("tail", [b"", _FOUND + _DATA, _FOUND + _DATA[:-1]])
def test_interrupt(client: Client, send: MagicMock, tail: bytes) -> None:
    """Keep a completed batch even if the agent aborts immediately after it."""
    send.return_value = _response(_END + tail, abort=True)
    with client.logs.collect(["/a"]) as stream:
        assert next(stream) == LogBatch((), "next")
        with pytest.raises(TransientTransportError):
            next(stream)
        assert list(stream) == []
    send.assert_called_once()


def test_follow(client: Client, send: MagicMock) -> None:
    """Keep positions across quiet groups and reject even a clean HTTP end."""
    send.return_value = _response(
        _FOUND
        + _DATA
        + _END
        + _END
        + _frame("cursor", cursor="changed")
        + _frame("data", file=1, offset=2, len=1)
        + b"x"
        + _END
    )
    with client.logs.follow(["/a", "/b*"]) as stream:
        send.assert_called_once()
        assert send.call_args.args == (
            "GET",
            "/v1/follow?path=%2Fa&path=%2Fb%2A&heartbeat_seconds=5",
        )
        assert next(stream) == LogBatch(
            (LogFound(1, "/a", 0), LogData(1, 0, b"\xff\n", "/a")), "next"
        )
        assert next(stream) == LogBatch((), "next")
        assert next(stream) == LogBatch((), "changed")
        assert next(stream) == LogBatch((LogData(1, 2, b"x", "/a"),), "next")
        with pytest.raises(ProtocolError):
            next(stream)
        assert list(stream) == []
    assert send.return_value.closed


def test_follow_resume(client: Client, send: MagicMock) -> None:
    """Only the caller reopens after an interrupted batch."""
    tail = _frame("data", file=1, offset=2, len=1) + b"x"
    send.return_value = _response(
        _FOUND + _DATA + _frame("cursor", cursor="+#%") + tail, abort=True
    )
    with client.logs.follow(["/a"]) as stream:
        saved = next(stream)
        with pytest.raises(AgentConnectionError):
            next(stream)
    send.assert_called_once()
    send.return_value = _response(
        _frame("found", file=1, path="/a", offset=2) + tail + _END
    )
    with client.logs.follow(
        ["/a"], cursor=saved.cursor, heartbeat_seconds=300, read_timeout=310
    ) as resumed:
        assert send.call_args.args == (
            "GET",
            "/v1/follow?path=%2Fa&heartbeat_seconds=300&cursor=%2B%23%25",
        )
        assert send.call_args.kwargs["timeout"].read_timeout == 310
        assert next(resumed).events == (
            LogFound(1, "/a", 2),
            LogData(1, 2, b"x", "/a"),
        )


def test_follow_open(client: Client, send: MagicMock) -> None:
    """Validate headers immediately but defer the first read until iteration."""
    send.return_value = http_response(200, b"", method="GET")
    with pytest.raises(ProtocolError):
        client.logs.follow(["/a"])
    assert send.return_value.closed

    opened = False

    def chunks() -> Iterator[bytes]:
        assert opened
        yield _END
        raise TimeoutError

    response = send.return_value = _response(_END)
    with (
        patch.object(response, "read_chunked", return_value=chunks()),
        client.logs.follow(["/a"], heartbeat_seconds=1) as stream,
    ):
        opened = True
        assert next(stream) == LogBatch((), "next")
        with pytest.raises(AgentTimeoutError):
            next(stream)
    assert send.call_count == 2


def test_follow_arguments(client: Client, send: MagicMock) -> None:
    """Require an explicit valid interval below the effective read timeout."""
    for bad in (None, True, 0, 1.5, 301):
        with pytest.raises(ConfigurationError):
            client.logs.follow(
                ["/a"], heartbeat_seconds=cast(int, bad), read_timeout=310
            )
    with pytest.raises(ConfigurationError):
        client.logs.follow(["/a"], heartbeat_seconds=30)
    with pytest.raises(ConfigurationError):
        client.logs.follow(["/a"], read_timeout=4)
    send.assert_not_called()


@pytest.mark.parametrize("continuous", [False, True])
def test_cancel(client: Client, send: MagicMock, continuous: bool) -> None:
    """A cancellation during a group discards even a buffered final cursor."""
    response = send.return_value = _response(_END)

    open_logs = client.logs.follow if continuous else client.logs.collect

    def chunks() -> Iterator[bytes]:
        yield _END + _FOUND + _DATA
        stream.cancel()
        yield _END

    with (
        patch.object(response, "read_chunked", return_value=chunks()),
        open_logs(["/a"]) as stream,
    ):
        assert next(stream) == LogBatch((), "next")
        with pytest.raises(StreamCancelledError):
            next(stream)
        assert list(stream) == []
    assert response.closed


def test_baseline(client: Client, send: MagicMock) -> None:
    """Expose all reported problems and never a partial cursor."""
    send.return_value = _response(_FOUND + _END)
    assert client.logs.baseline(["/a"]) == LogBaseline("next", (LogFound(1, "/a", 0),))
    assert send.call_args.args == ("GET", "/v1/follow?path=%2Fa&once=true&start=end")
    send.return_value = _response(
        _FOUND
        + _frame("error", message="denied", path="/b")
        + _END
        + _frame("error", message="limit")
        + _END
    )
    with pytest.raises(IncompleteBaselineError) as caught:
        client.logs.baseline(["/*"], read_timeout=10)
    assert send.call_args.kwargs["timeout"].read_timeout == 10
    assert pickle.loads(pickle.dumps(caught.value)).errors == (
        LogError("denied", "/b"),
        LogError("limit"),
    )
    send.return_value = _response(_FOUND + _END, abort=True)
    with pytest.raises(TransientTransportError):
        client.logs.baseline(["/a"])
    for bad in (b"", _FOUND, _FOUND + _DATA + _END):
        send.return_value = _response(bad)
        with pytest.raises(ProtocolError):
            client.logs.baseline(["/a"])


def test_arguments(client: Client, send: MagicMock) -> None:
    """Reject invalid path sequences, cursors and timeouts before opening."""
    for paths in ("a", b"a", [], ["a"] * 65, [""], [None], ["\x00"], ["\ud800"], {"a"}):
        with pytest.raises(ConfigurationError):
            client.logs.collect(cast(Sequence[str], paths))
    for cursor in ("", "\ud800", 1):
        with pytest.raises(ConfigurationError):
            client.logs.collect(["/a"], cursor=cast(str, cursor))
    with pytest.raises(ConfigurationError):
        client.logs.baseline(["/a"], read_timeout=0)
    send.assert_not_called()


def test_payload_limit(client: Client, send: MagicMock) -> None:
    """Count skipped bytes and enforce the strict upper bound per group."""
    chunk = _frame("future", len=65536) + bytes(65536)
    good = 16 * chunk + _frame("future", len=65535) + bytes(65535) + _END
    bad = 17 * chunk + _END
    send.return_value = _response(good + good + bad)
    with client.logs.collect(["/a"]) as stream:
        assert next(stream) == next(stream) == LogBatch((), "next")
        with pytest.raises(ProtocolError, match="payload limit"):
            next(stream)
    send.return_value = _response(good + good)
    with pytest.raises(ProtocolError, match="payload limit"):
        client.logs.baseline(["/a"])


@pytest.mark.parametrize(
    "limit,value", [("_MAX_HEADERS", len(_END) * 2), ("_MAX_FRAMES", 2)]
)
def test_group_limits(client: Client, send: MagicMock, limit: str, value: int) -> None:
    """Only ordinary collection resets the budget after each cursor."""
    with patch("remote_agent.logs." + limit, value):
        send.return_value = _response(_END * 3 + _frame("future") * 2 + _END)
        with client.logs.collect(["/a"]) as stream:
            for _ in range(3):
                assert next(stream) == LogBatch((), "next")
            with pytest.raises(ProtocolError, match="group exceeds"):
                next(stream)
        send.return_value = _response(_END * 3)
        with pytest.raises(ProtocolError, match="group exceeds"):
            client.logs.baseline(["/a"])


@pytest.mark.parametrize(
    "later",
    [b"", _frame("renamed", file=1, path="/x"), _frame("truncated", file=1), _DATA],
)
def test_active_limit(client: Client, send: MagicMock, later: bytes) -> None:
    """A silent retirement can free a slot even without a removal frame."""
    many = b"".join(
        _frame("found", file=i, path=f"/{i}", offset=0) for i in range(2, 258)
    )
    send.return_value = _response(_FOUND + _ERROR + _END + later + _END + many + _END)
    with client.logs.collect(["/*"]) as stream:
        assert len(list(stream)) == 3
    send.return_value = _response(_FOUND + _END + many + _END)
    with client.logs.collect(["/*"]) as stream:
        next(stream)
        with pytest.raises(ProtocolError, match="active"):
            next(stream)


@pytest.mark.parametrize("limit,value", [("_MAX_PATH_BYTES", 3), ("_MAX_FILES", 1)])
def test_retained_state(
    client: Client, send: MagicMock, limit: str, value: int
) -> None:
    """Repeated read failures cannot accumulate state without bound."""
    send.return_value = _response(
        _FOUND + _ERROR + _END + _frame("found", file=2, path="/b", offset=0) + _END
    )
    with (
        patch("remote_agent.logs." + limit, value),
        client.logs.collect(["/*"]) as stream,
    ):
        next(stream)
        with pytest.raises(ProtocolError):
            next(stream)
