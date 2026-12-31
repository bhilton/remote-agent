"""Exercise live output across HTTP boundaries and cancellation races."""

from collections.abc import Iterator
from concurrent.futures import ThreadPoolExecutor
from threading import Event
from typing import cast
from unittest.mock import MagicMock, patch

import pytest
from conftest import http_response
from urllib3 import HTTPResponse

from remote_agent import (
    AgentError,
    AgentTimeoutError,
    Client,
    ConfigurationError,
    OutputData,
    OutputHeartbeat,
    ProtocolError,
    StreamCancelledError,
    TransientTransportError,
)

_MEDIA = "application/vnd.remote-agent.output"
_TYPE = f"Content-Type: {_MEDIA}\r\n"
_CHUNKED = _TYPE + "Transfer-Encoding: chunked"
_BEAT = b'{"event":"heartbeat"}\n'
_DATA = b'{"event":"data","offset":0,"len":2}\nab'


def _fixed(body: bytes, extra: int = 0) -> HTTPResponse:
    return http_response(
        200, body, _TYPE + f"Content-Length: {len(body) + extra}", method="GET"
    )


def _chunk(data: bytes) -> bytes:
    return f"{len(data):x}\r\n".encode() + data + b"\r\n"


def test_padded_length(client: Client, send: MagicMock) -> None:
    """A fixed-length live response can have HTTP whitespace around its length."""
    send.return_value = http_response(
        200, _DATA, _TYPE + f"Content-Length: {len(_DATA)} \t", method="GET"
    )
    with client.processes.follow_stdout("p") as stream:
        assert list(stream) == [OutputData(0, b"ab")]


def test_events(client: Client, send: MagicMock) -> None:
    """Deliver complete binary events even with every byte in a separate chunk."""
    body = (
        b'{"event":"data","offset":3,"len":2,"future":true}\n\xff\n'
        b'{"event":"future","len":3}\n\n\x00x{"event":"future"}\n'
        + _BEAT
        + b'{"event":"data","offset":5,"len":1}\n{'
    )
    wire = b"".join(_chunk(bytes([byte])) for byte in body) + b"0\r\n\r\n"
    send.return_value = http_response(200, wire, _CHUNKED, method="GET")
    stream = client.processes.follow_stderr(
        "a/b", offset=3, heartbeat_seconds=300, read_timeout=301
    )
    send.assert_called_once()
    assert send.call_args.args == (
        "GET",
        "/v1/processes/a%2Fb/stderr?follow=true&offset=3&heartbeat_seconds=300",
    )
    options = send.call_args.kwargs
    assert options["headers"] == {"Connection": "close", "Accept": _MEDIA}
    assert options["timeout"].read_timeout == 301
    assert (
        options["retries"] is options["redirect"] is options["preload_content"] is False
    )
    assert list(stream) == [
        OutputData(3, b"\xff\n"),
        OutputHeartbeat(),
        OutputData(5, b"{"),
    ]
    assert send.return_value.closed
    stream.cancel()
    assert list(stream) == []


@pytest.mark.parametrize("heartbeat", [0, 301, True, 1.5, "1"])
def test_invalid_heartbeat(client: Client, send: MagicMock, heartbeat: object) -> None:
    """Only integral quiet intervals within the API range are accepted."""
    with pytest.raises(ConfigurationError):
        client.processes.follow_stdout("p", heartbeat_seconds=cast(int, heartbeat))
    send.assert_not_called()


def test_arguments(client: Client, send: MagicMock) -> None:
    """Use the client timeout unless an override allows a longer heartbeat."""
    for offset in [-1, True, 2**63]:
        with pytest.raises(ConfigurationError):
            client.processes.follow_stdout("p", offset=offset)
    for timeout in [None, 30, 1, float("inf"), float("nan")]:
        with pytest.raises(ConfigurationError):
            client.processes.follow_stdout(
                "p", heartbeat_seconds=30, read_timeout=timeout
            )
    send.assert_not_called()


@pytest.mark.parametrize(
    "headers",
    [
        _TYPE,
        "Content-Length: 1",
        _TYPE + "Content-Length: -1",
        _TYPE + "Content-Length: 1\r\nContent-Length: 1",
        _TYPE + "Transfer-Encoding: gzip, chunked",
        _CHUNKED + "\r\nContent-Length: 1",
        _CHUNKED + "\r\nContent-Encoding: gzip",
        _CHUNKED + "\r\nContent-Range: bytes 0-1/2",
        _TYPE + _CHUNKED,
        "Content-Type: application/octet-stream\r\nContent-Length: 1",
    ],
)
def test_headers(client: Client, send: MagicMock, headers: str) -> None:
    """Never guess framing from apparently valid command bytes."""
    send.return_value = http_response(200, b"", headers)
    with pytest.raises(ProtocolError):
        client.processes.follow_stdout("p")
    assert send.return_value.closed


@pytest.mark.parametrize(
    ("status", "media"),
    [
        (206, "application/json"),
        (302, "application/json"),
        (500, _MEDIA),
        (400, "application/json; charset=utf-8\r\nContent-Type: text/plain"),
        (400, "application/json, text/plain"),
        (500, "application/json;broken"),
    ],
)
def test_endless_error(
    client: Client, send: MagicMock, status: int, media: str
) -> None:
    """An unexpected stream may never end, even with an error status."""
    response = http_response(status, b"", f"Content-Type: {media}")
    send.return_value = response
    with (
        patch.object(response, "read", side_effect=AssertionError),
        pytest.raises(ProtocolError),
    ):
        client.processes.follow_stdout("p")
    assert response.closed


def test_refusal(client: Client, send: MagicMock) -> None:
    """Return the agent diagnostic at open."""
    body = b'{"error":{"code":"offset_out_of_range","message":"short"}}'
    send.return_value = http_response(
        416, body, f"Content-Type: application/json\r\nContent-Length: {len(body)}"
    )
    with pytest.raises(AgentError, match="offset_out_of_range"):
        client.processes.follow_stdout("p")
    assert send.return_value.closed


@pytest.mark.parametrize(
    "bad",
    [
        b"{",
        _DATA[:-1],
        b"[]\n",
        b"null\n",
        b"{}\n",
        b'{"event":""}\n',
        b'{"event":"\xff"}\n',
        b'{"event":"heartbeat","len":1}\nx',
        b'{"event":"heartbeat","offset":0}\n',
        b'{"event":"future","len":0}\n',
        b'{"event":"future","len":65537}\n',
        b'{"event":"future","offset":null}\n',
        b'{"event":"data","offset":0}\n',
        b'{"event":"data","offset":0,"len":0}\n',
        b'{"event":"data","offset":0,"len":65537}\n',
        b'{"event":"data","len":1}\nx',
        b'{"event":"data","offset":false,"len":1}\nx',
        b'{"event":"data","offset":1,"len":1}\nx',
        b'{"event":"future","len":1}\n',
        b'{"event":"data","offset":0,"len":true}\nx',
        b'{"event":"future","extra":NaN}\n',
    ],
)
def test_bad_frame(client: Client, send: MagicMock, bad: bytes) -> None:
    """A clean HTTP end does not excuse a partial frame."""
    send.return_value = _fixed(_BEAT + bad)
    stream = client.processes.follow_stdout("p")
    assert next(stream) == OutputHeartbeat()
    with pytest.raises(ProtocolError):
        next(stream)
    stream.cancel()
    assert list(stream) == []
    assert send.return_value.closed


def test_limits(client: Client, send: MagicMock) -> None:
    """Check both sides of the header, payload and end offset limits."""
    beat = _BEAT.rjust(4 << 20)
    payload = bytes(65536)
    offset = 2**63 - 1 - len(payload)
    frame = f'{{"event":"data","offset":{offset},"len":65536}}\n'.encode() + payload
    send.return_value = _fixed(beat + frame + b" " + beat)
    stream = client.processes.follow_stdout("p", offset=offset)
    assert next(stream) == OutputHeartbeat()
    assert next(stream) == OutputData(offset, payload)
    with pytest.raises(ProtocolError):
        next(stream)
    send.return_value = _fixed(
        frame.replace(str(offset).encode(), str(offset + 1).encode())
    )
    with pytest.raises(ProtocolError):
        next(client.processes.follow_stdout("p", offset=offset + 1))


@pytest.mark.parametrize("tail", [b"", b"{", _DATA[:-1]])
@pytest.mark.parametrize("chunked", [True, False])
def test_disconnect(
    client: Client, send: MagicMock, tail: bytes, chunked: bool
) -> None:
    """Only normal HTTP completion can confirm the last event."""
    body = _BEAT + tail
    send.return_value = (
        http_response(200, _chunk(body), _CHUNKED) if chunked else _fixed(body, 1)
    )
    stream = client.processes.follow_stdout("p")
    assert next(stream) == OutputHeartbeat()
    with pytest.raises(TransientTransportError):
        next(stream)
    assert list(stream) == []
    assert send.return_value.closed
    send.assert_called_once()


def test_buffered_cancel(client: Client, send: MagicMock) -> None:
    """Discard even fully buffered events and let the reader close."""
    response = _fixed(_BEAT + _DATA)
    send.return_value = response
    with client.processes.follow_stdout("p") as stream:
        assert send.call_args.args[1].endswith(
            "stdout?follow=true&offset=0&heartbeat_seconds=5"
        )
        assert next(stream) == OutputHeartbeat()
        stream.cancel()
        stream.cancel()
        with pytest.raises(StreamCancelledError):
            next(stream)
        assert list(stream) == []
    assert response.closed


def test_early_exit(client: Client, send: MagicMock) -> None:
    """Close without draining or signalling cancellation."""
    send.return_value = _fixed(_BEAT, 1)
    with client.processes.follow_stdout("p") as stream:
        assert next(stream) == OutputHeartbeat()
    stream.cancel()
    assert list(stream) == []
    assert send.return_value.closed


@pytest.mark.parametrize(
    "result", [b"b", b"", ConnectionResetError(), KeyboardInterrupt()]
)
def test_pending_cancel(
    client: Client, send: MagicMock, result: bytes | BaseException
) -> None:
    """Interrupt a pending payload read without closing from the cancelling thread."""
    response = _fixed(_DATA)
    send.side_effect = [response, _fixed(_BEAT)]
    blocked = Event()
    wake = Event()

    def read(*args: object, **kwargs: object) -> bytes:
        if not blocked.is_set():
            blocked.set()
            return _DATA[:-1]
        waiting.set()
        assert wake.wait(5)
        if isinstance(result, BaseException):
            raise result
        return result

    waiting = Event()
    with (
        patch.object(response, "read1", side_effect=read),
        patch("remote_agent._tls.WINDOWS", False),
        patch.object(response, "shutdown", side_effect=wake.set) as shutdown,
        patch.object(response, "close", wraps=response.close) as close,
        ThreadPoolExecutor(1) as pool,
        client.processes.follow_stdout("p") as stream,
    ):
        pending = pool.submit(next, stream)
        assert waiting.wait(5)
        assert list(client.processes.follow_stderr("p")) == [OutputHeartbeat()]
        close.assert_not_called()
        stream.cancel()
        stream.cancel()
        with pytest.raises(
            KeyboardInterrupt
            if isinstance(result, KeyboardInterrupt)
            else StreamCancelledError
        ):
            pending.result(timeout=5)
        shutdown.assert_called_once()
        close.assert_called_once()
        assert list(stream) == []


def test_cancel_before_read(client: Client, send: MagicMock) -> None:
    """A preempted first read must never wait for a frame."""
    response = _fixed(_BEAT)
    send.return_value = response
    with (
        patch.object(response, "read1", side_effect=AssertionError),
        client.processes.follow_stdout("p") as stream,
    ):
        stream.cancel()
        with pytest.raises(StreamCancelledError):
            next(stream)
        assert list(stream) == []
        assert response.closed


def test_cancel_at_eof(client: Client, send: MagicMock) -> None:
    """Cancel before completion is committed, even if HTTP ends cleanly."""
    response = http_response(200, b"0\r\n\r\n", _CHUNKED)
    send.return_value = response
    waiting, wake = Event(), Event()

    def finish() -> Iterator[bytes]:
        waiting.set()
        assert wake.wait(5)
        yield from ()

    with (
        patch.object(response, "read_chunked", return_value=finish()),
        patch("remote_agent._tls.WINDOWS", False),
        patch.object(response, "shutdown", side_effect=wake.set),
        ThreadPoolExecutor(1) as pool,
        client.processes.follow_stdout("p") as stream,
    ):
        pending = pool.submit(next, stream)
        assert waiting.wait(5)
        stream.cancel()
        with pytest.raises(StreamCancelledError):
            pending.result(timeout=5)
        assert list(stream) == []


def test_resume(client: Client, send: MagicMock) -> None:
    """Reopen from retained bytes even when the last full frame was longer."""
    send.side_effect = [
        _fixed(_DATA + b"{", 1),
        _fixed(b'{"event":"data","offset":1,"len":2}\nbc'),
    ]
    with client.processes.follow_stdout("p") as stream:
        first = next(stream)
        assert isinstance(first, OutputData)
        saved = first.data[:1]
        with pytest.raises(TransientTransportError):
            next(stream)
    send.assert_called_once()
    with client.processes.follow_stdout("p", offset=len(saved)) as resumed:
        assert "offset=1&" in send.call_args.args[1]
        assert (
            saved + b"".join(e.data for e in resumed if isinstance(e, OutputData))
            == b"abc"
        )


def test_timeout(client: Client, send: MagicMock) -> None:
    """An inactive reader fails once, leaving retry to the caller."""
    response = _fixed(_DATA)
    send.return_value = response
    with (
        patch.object(response, "read1", side_effect=TimeoutError),
        client.processes.follow_stdout("p") as stream,
    ):
        with pytest.raises(AgentTimeoutError):
            next(stream)
        assert list(stream) == []
        assert response.closed
        send.assert_called_once()
