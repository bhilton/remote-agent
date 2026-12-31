"""Exercise finite file and output streams and recovery from partial reads."""

import http.client
from io import BytesIO
from typing import Any
from unittest.mock import MagicMock, patch

import pytest
from conftest import http_response
from urllib3 import HTTPResponse, exceptions

import remote_agent
from remote_agent import (
    AgentError,
    AgentTimeoutError,
    Client,
    ConfigurationError,
    ProtocolError,
    TransportError,
)

_MAX = (1 << 63) - 1


def _reply(body: bytes, status: int = 200, /, **headers: str) -> HTTPResponse:
    return HTTPResponse(
        body=BytesIO(body),
        status=status,
        headers={
            "Content-Type": "application/octet-stream",
            "Content-Length": str(len(body)),
            **headers,
        },
        preload_content=False,
    )


@pytest.mark.parametrize("offset", [-1, _MAX + 1, True, 1.5, "1", None])
def test_invalid_offset(client: Client, send: MagicMock, offset: Any) -> None:
    """Only a nonnegative signed 64-bit integer names a position."""
    for open_stream in (client.processes.stdout, client.processes.stderr):
        with pytest.raises(ConfigurationError):
            open_stream("p", offset=offset)
        with pytest.raises(ConfigurationError):
            open_stream("..")
    with pytest.raises(ConfigurationError):
        client.files.read("/file", offset=offset)
    send.assert_not_called()


def test_binary(client: Client, send: MagicMock) -> None:
    """Read arbitrary bytes incrementally from a single finite request."""
    body = bytes(range(256)) * 10000
    reply = _reply(
        body,
        **{
            "Content-Type": "Application/Octet-Stream; param=value",
            "Content-Encoding": "Identity",
        },
    )
    send.return_value = reply
    with (
        patch.object(reply, "read1", wraps=reply.read1) as read,
        client.processes.stderr("a/b?", offset=7) as stream,
    ):
        assert isinstance(stream, remote_agent.ReadStream)
        assert iter(stream) is stream
        assert stream.end_offset == len(body) + 7
        with pytest.raises(AttributeError):
            stream.end_offset = 1  # type: ignore[misc]
        send.assert_called_once()
        assert send.call_args.args == ("GET", "/v1/processes/a%2Fb%3F/stderr?offset=7")
        for key in ("retries", "redirect", "preload_content"):
            assert send.call_args.kwargs[key] is False
        assert reply.tell() == 0
        chunks = list(stream)
        assert all(0 < len(chunk) <= 65536 for chunk in chunks)
        assert b"".join(chunks) == body
        assert read.called
        for call in read.call_args_list:
            assert 0 < call.args[0] <= 65536 and call.kwargs["decode_content"] is False
    assert not list(stream)


@pytest.mark.parametrize("status", [302, 206, 404, 416])
def test_status(client: Client, send: MagicMock, status: int) -> None:
    """Expose API errors at open, rejecting redirects and partial HTTP replies."""
    reply = _reply(b'{"error":{"code":"future","message":"detail"}}', status)
    send.return_value = reply
    if status >= 400:
        with pytest.raises(AgentError) as error:
            client.processes.stdout("p")
        exc = error.value
        assert (exc.status, exc.code, exc.message) == (status, "future", "detail")
    else:
        with pytest.raises(ProtocolError):
            client.processes.stdout("p")
        assert reply.tell() == 0
    assert reply.closed
    send.assert_called_once()


@pytest.mark.parametrize(
    ("length", "body"), [("1 ", b"x"), ("1\t", b"x"), ("\t001 \t", b"x"), ("0\t", b"")]
)
def test_length_whitespace(
    client: Client, send: MagicMock, length: str, body: bytes
) -> None:
    """HTTP parsers can preserve trailing whitespace in a valid field."""
    send.return_value = http_response(
        200,
        body,
        f"Content-Type: application/octet-stream\r\nContent-Length:{length}",
        method="GET",
    )
    with client.processes.stdout("p", offset=3) as stream:
        assert stream.end_offset == 3 + len(body)
        assert b"".join(stream) == body
    assert send.return_value.closed


@pytest.mark.parametrize(
    ("header", "value"),
    [
        ("Content-Type", None),
        ("Content-Type", "text/plain"),
        ("Content-Type", "application/octet-stream; p=x, text/plain"),
        ("Content-Encoding", "gzip"),
        ("Transfer-Encoding", "identity"),
        ("Transfer-Encoding", "chunked"),
        ("Content-Range", "bytes 1-1/2"),
        ("Content-Length", None),
        ("Content-Length", ""),
        ("Content-Length", " \t "),
        ("Content-Length", "1 0"),
        ("Content-Length", "1\t0"),
        ("Content-Length", "1.0"),
        ("Content-Length", "\u00a01"),
        ("Content-Length", "1\v"),
        ("Content-Length", "1\f"),
        ("Content-Length", "1\r"),
        ("Content-Length", "1\n"),
        ("Content-Length", "+1"),
        ("Content-Length", "1_0"),
        ("Content-Length", "\u0661"),
        ("Content-Length", "1, 1"),
        ("Content-Length", "1, 2"),
        ("Content-Length", str(_MAX + 1)),
        ("Content-Length", str(_MAX)),
        pytest.param("Content-Length", "9" * 5000, id="integer-conversion-limit"),
    ],
)
def test_invalid_headers(
    client: Client, send: MagicMock, header: str, value: str | None
) -> None:
    """Never expose or read bytes with an unreliable boundary."""
    reply = _reply(b"x")
    if value is None:
        del reply.headers[header]
    else:
        reply.headers[header] = value
    send.return_value = reply
    with pytest.raises(ProtocolError):
        client.processes.stdout("p", offset=1)
    assert reply.closed and reply.tell() == 0


def test_padded_length_overflow(client: Client, send: MagicMock) -> None:
    """The parsed length still has to fit at the requested offset."""
    reply = _reply(b"x", **{"Content-Length": " \t1 "})
    send.return_value = reply
    with pytest.raises(ProtocolError, match="end offset exceeds int64"):
        client.processes.stdout("p", offset=_MAX)
    assert reply.closed and reply.tell() == 0


def test_conflict(client: Client, send: MagicMock) -> None:
    """urllib3 can reject conflicting lengths before returning the response."""
    send.side_effect = exceptions.InvalidHeader("conflicting lengths")
    with pytest.raises(ProtocolError):
        client.processes.stdout("p")
    send.assert_called_once()


@pytest.mark.parametrize("remaining", [b"c", b"cdefg"])
@pytest.mark.parametrize("length", ["5", " \t5 "])
def test_disconnect(
    client: Client, send: MagicMock, remaining: bytes, length: str
) -> None:
    """Keep the observed end even if a later attempt is shorter or longer."""
    broken = _reply(b"ab", **{"Content-Length": length})
    send.side_effect = [broken, _reply(remaining)]
    with client.processes.stdout("p") as first:
        assert first.end_offset == 5
        saved = next(first)
        assert saved == b"ab"
        with pytest.raises(remote_agent.TransientTransportError):
            next(first)
        assert broken.closed and not list(first)
    send.assert_called_once()
    with client.processes.stdout("p", offset=len(saved)) as second:
        assert second.end_offset == 2 + len(remaining)
        assert b"".join(second) == remaining
    assert first.end_offset == 5
    assert [call.args[1] for call in send.call_args_list] == [
        "/v1/processes/p/stdout?offset=0",
        "/v1/processes/p/stdout?offset=2",
    ]


@pytest.mark.parametrize("body", [b"", b"x"])
def test_exhaustion(client: Client, send: MagicMock, body: bytes) -> None:
    """Even an empty response must return a usable connection to the pool."""
    sock, pool, connection = MagicMock(), MagicMock(), MagicMock()
    sock.makefile.return_value = BytesIO(
        f"HTTP/1.1 200 OK\r\nContent-Length: {len(body)}\r\n\r\n".encode() + body
    )
    raw = http.client.HTTPResponse(sock)
    raw.begin()
    send.return_value = HTTPResponse(
        body=raw,
        original_response=raw,
        pool=pool,
        connection=connection,
        status=200,
        headers={
            "Content-Type": "application/octet-stream",
            "Content-Length": f"0{len(body)}",
        },
        preload_content=False,
    )
    stream = client.processes.stdout("p", offset=_MAX - len(body))
    assert stream.end_offset == _MAX
    assert b"".join(stream) == body
    assert raw.isclosed()
    pool._put_conn.assert_called_once_with(connection)
    stream.close()
    stream.close()
    connection.close.assert_not_called()


@pytest.mark.parametrize("failure", [OSError("write failed"), KeyboardInterrupt()])
def test_consumer_error(
    client: Client, send: MagicMock, failure: BaseException
) -> None:
    """Local exceptions escape unchanged while unread bytes are discarded."""
    reply = _reply(b"x" * 100000)
    send.return_value = reply
    with pytest.raises(type(failure)) as error, client.processes.stdout("p") as stream:
        next(stream)
        raise failure
    assert error.value is failure
    assert reply.closed and reply.tell() < 100000
    stream.close()
    assert not list(stream)


@pytest.mark.parametrize(
    ("failure", "expected"),
    [(TimeoutError(), AgentTimeoutError), (KeyboardInterrupt(), KeyboardInterrupt)],
)
def test_read_failure(
    client: Client,
    send: MagicMock,
    failure: BaseException,
    expected: type[BaseException],
) -> None:
    """A cancelled or timed-out read must close even outside a with block."""
    reply = _reply(b"x")
    send.return_value = reply
    stream = client.processes.stdout("p")
    with patch.object(reply, "read1", side_effect=failure), pytest.raises(expected):
        next(stream)
    assert reply.closed and not list(stream)
    send.assert_called_once()


@pytest.fixture
def connected(send: MagicMock) -> MagicMock:
    """Give the response a connection whose close can be observed or interrupted."""
    connection = MagicMock()
    send.return_value = HTTPResponse(
        body=BytesIO(b"x"),
        connection=connection,
        status=200,
        headers={"Content-Type": "application/octet-stream", "Content-Length": "1"},
        preload_content=False,
    )
    return connection


def test_close_before_read(
    client: Client, send: MagicMock, connected: MagicMock
) -> None:
    """Never put an unread response back into circulation on a live connection."""
    reply = send.return_value
    stream = client.processes.stdout("p")
    stream.close()
    stream.close()
    assert not list(stream)
    assert reply.closed and reply.tell() == 0
    connected.close.assert_called_once()


def test_close_failure(client: Client, connected: MagicMock) -> None:
    """Report standalone cleanup errors once through the transport hierarchy."""
    failure = OSError("close failed")
    connected.close.side_effect = failure
    stream = client.processes.stdout("p")
    with pytest.raises(TransportError) as error:
        stream.close()
    assert error.value.__cause__ is failure
    stream.close()
    connected.close.assert_called_once()


def test_close_during_cancellation(client: Client, connected: MagicMock) -> None:
    """Preserve the caller's cancellation even if discarding the socket fails."""
    connected.close.side_effect = OSError("close failed")
    failure = KeyboardInterrupt()
    with pytest.raises(KeyboardInterrupt) as error, client.processes.stdout("p"):
        raise failure
    assert error.value is failure
    connected.close.assert_called_once()


def test_close_after_invalid_headers(
    client: Client, send: MagicMock, connected: MagicMock
) -> None:
    """A malformed response remains a protocol error even if close fails."""
    connected.close.side_effect = OSError("close failed")
    del send.return_value.headers["Content-Type"]
    with pytest.raises(ProtocolError):
        client.processes.stdout("p")
    connected.close.assert_called_once()


def test_close_after_timeout(
    client: Client, send: MagicMock, connected: MagicMock
) -> None:
    """Keep a read timeout distinct from a subsequent cleanup failure."""
    connected.close.side_effect = OSError("close failed")
    stream = client.processes.stdout("p")
    with (
        patch.object(send.return_value, "read1", side_effect=TimeoutError),
        pytest.raises(AgentTimeoutError),
    ):
        next(stream)
    connected.close.assert_called_once()


def test_duplicate_media(client: Client, send: MagicMock) -> None:
    """A parameter on the first media type can hide a second header."""
    reply = _reply(b"x")
    reply.headers["Content-Type"] = "application/octet-stream; param=value"
    reply.headers.add("Content-Type", "text/plain")
    send.return_value = reply
    with pytest.raises(ProtocolError):
        client.processes.stdout("p")
    assert reply.closed and reply.tell() == 0


def test_excess_bytes(client: Client, send: MagicMock) -> None:
    """Never deliver a chunk extending beyond the advertised end."""
    reply = _reply(b"ab", **{"Content-Length": "1"})
    send.return_value = reply
    stream = client.processes.stdout("p")
    with pytest.raises(ProtocolError):
        next(stream)
    assert reply.closed and not list(stream)


def test_early_eof(client: Client, send: MagicMock) -> None:
    """The length still establishes loss if the reader returns EOF silently."""
    reply = _reply(b"x")
    send.return_value = reply
    with (
        patch.object(reply, "read1", return_value=b""),
        pytest.raises(remote_agent.TransientTransportError),
    ):
        next(client.processes.stdout("p"))
    assert reply.closed


@pytest.mark.parametrize(
    ("path", "encoded"),
    [
        ("/a +#%雪?&offset=1", "%2Fa%20%2B%23%25%E9%9B%AA%3F%26offset%3D1"),
        (r"C:\dir\data", "C%3A%5Cdir%5Cdata"),
        (r"\\server\share\data", "%5C%5Cserver%5Cshare%5Cdata"),
    ],
)
def test_file_eof(client: Client, send: MagicMock, path: str, encoded: str) -> None:
    """Keep the target spelling and use only the offset query, even at EOF."""
    reply = _reply(b"")
    send.return_value = reply
    with client.files.read(path, offset=_MAX) as stream:
        assert stream.end_offset == _MAX and not list(stream)
    assert reply.closed
    send.assert_called_once_with(
        "GET",
        f"/v1/files/content?path={encoded}&offset={_MAX}",
        body=None,
        headers=None,
        retries=False,
        redirect=False,
        preload_content=False,
    )


def test_file_past_eof(client: Client, send: MagicMock) -> None:
    """A 416 may carry the current length without changing the agent error."""
    reply = _reply(
        b'{"error":{"code":"offset_out_of_range","message":"past end"}}',
        416,
        **{"Content-Range": "bytes */2", "Content-Type": "application/json"},
    )
    send.return_value = reply
    with pytest.raises(AgentError) as error:
        client.files.read("/file", offset=3)
    assert (error.value.status, error.value.code) == (416, "offset_out_of_range")
    assert reply.closed
    send.assert_called_once()


@pytest.mark.parametrize(
    ("status", "headers"),
    [
        (206, {}),
        (200, {"Content-Range": "bytes 0-0/2"}),
        (200, {"Content-Length": "-1"}),
    ],
)
def test_invalid_file_response(
    client: Client, send: MagicMock, status: int, headers: dict[str, str]
) -> None:
    """Refuse ambiguous byte positions before exposing the body."""
    reply = _reply(b"x", status, **headers)
    send.return_value = reply
    with pytest.raises(ProtocolError):
        client.files.read("/file")
    assert reply.closed and reply.tell() == 0


def test_large_file(client: Client, send: MagicMock) -> None:
    """Stream beyond the JSON limit without reading ahead."""
    body = bytes(range(256)) * 65537
    reply = _reply(body)
    send.return_value = reply
    with client.files.read("/file") as stream:
        assert isinstance(stream, remote_agent.ReadStream)
        assert stream.end_offset == len(body) and reply.tell() == 0
        saved = 0
        for chunk in stream:
            assert 0 < len(chunk) <= 65536
            assert chunk == body[saved : saved + len(chunk)]
            saved += len(chunk)
            assert reply.tell() == saved
        assert saved == len(body)
    assert reply.closed
    send.assert_called_once()


def test_file_resume(client: Client, send: MagicMock) -> None:
    """Resume from retained bytes and detect a shorter retry before appending."""
    broken = _reply(b"abcd", **{"Content-Length": "6"})
    shorter = _reply(b"cde")
    send.side_effect = [broken, shorter, _reply(b"cdef")]
    with client.files.read("/file") as first:
        chunk = next(first)
        assert chunk == b"abcd"
        saved = chunk[:2]
        with pytest.raises(remote_agent.TransientTransportError):
            next(first)
        assert broken.closed and first.end_offset == 6
    send.assert_called_once()
    with client.files.read("/file", offset=len(saved)) as retry:
        assert retry.end_offset == 5 < first.end_offset
    assert shorter.closed and shorter.tell() == 0
    with client.files.read("/file", offset=len(saved)) as resumed:
        assert resumed.end_offset == first.end_offset
        assert saved + b"".join(resumed) == b"abcdef"
    assert [call.args[1] for call in send.call_args_list] == [
        f"/v1/files/content?path=%2Ffile&offset={offset}" for offset in (0, 2, 2)
    ]
