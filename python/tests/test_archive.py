"""Check directory selection and HTTP completion independently of tar parsing."""

from collections.abc import Sequence
from typing import cast
from unittest.mock import MagicMock, patch

import pytest
from conftest import http_response
from urllib3 import HTTPResponse

from remote_agent import (
    AgentError,
    Client,
    ConfigurationError,
    ProtocolError,
    TransientTransportError,
)

_TAR = "Content-Type: application/x-tar\r\n"
_CHUNKED = _TAR + "Transfer-Encoding: chunked"


def _response(headers: str, body: bytes = b"", status: int = 200) -> HTTPResponse:
    return http_response(status, body, headers, method="GET")


@pytest.mark.parametrize("chunked", [False, True])
def test_archive(client: Client, send: MagicMock, chunked: bool) -> None:
    """Keep chunks bounded even when one wire chunk exceeds the read size."""
    data = bytes(range(256)) * 513
    if chunked:
        response = _response(
            _CHUNKED, f"{len(data):x}\r\n".encode() + data + b"\r\n0\r\n\r\n"
        )
    else:
        response = _response(_TAR + f"Content-Length: {len(data)}", data)
    send.return_value = response
    stream = client.files.archive(
        "/a+b", include=["x &雪/**", "?"], exclude=("a#%", "b")
    )
    chunks = list(stream)
    assert response.closed
    assert all(0 < len(chunk) <= 65536 for chunk in chunks)
    assert b"".join(chunks) == data
    send.assert_called_once_with(
        "GET",
        "/v1/files/archive?path=%2Fa%2Bb&include=x%20%26%E9%9B%AA%2F%2A%2A"
        "&include=%3F&exclude=a%23%25&exclude=b",
        body=None,
        headers=None,
        retries=False,
        redirect=False,
        preload_content=False,
    )


@pytest.mark.parametrize(
    "invalid", ["", "abc", b"", bytearray(), memoryview(b""), set(), [1], ["\ud800"]]
)
def test_invalid_patterns(client: Client, send: MagicMock, invalid: object) -> None:
    """An empty binary value must never silently select a whole tree."""
    patterns = cast(Sequence[str], invalid)
    with pytest.raises(ConfigurationError):
        client.files.archive("/a", include=patterns)
    with pytest.raises(ConfigurationError):
        client.files.archive("/a", exclude=patterns)
    send.assert_not_called()


@pytest.mark.parametrize(
    "headers",
    [
        _TAR,
        "Content-Length: 1",
        _TAR + "Content-Type: text/plain\r\nContent-Length: 1",
        _TAR + "Content-Length: -1",
        _TAR + "Content-Length: 1\r\nContent-Length: 1",
        _TAR + "Transfer-Encoding: gzip, chunked",
        _CHUNKED + "\r\nContent-Length: 1",
        _CHUNKED + "\r\nContent-Encoding: gzip",
        _CHUNKED + "\r\nContent-Range: bytes 0-1/2",
    ],
)
def test_archive_headers(client: Client, send: MagicMock, headers: str) -> None:
    """Refuse transformed, partial and ambiguously framed archives."""
    send.return_value = _response(headers)
    with pytest.raises(ProtocolError):
        client.files.archive("/a")
    assert send.return_value.closed


@pytest.mark.parametrize("status", [206, 400])
def test_archive_error(client: Client, send: MagicMock, status: int) -> None:
    """Keep agent diagnostics and refuse partial success."""
    body = b'{"error":{"code":"invalid_request","message":"bad pattern"}}'
    send.return_value = _response(_TAR + f"Content-Length: {len(body)}", body, status)
    with pytest.raises(
        AgentError if status == 400 else ProtocolError, match=str(status)
    ):
        client.files.archive("/a", include=["../*"])
    assert send.return_value.closed


@pytest.mark.parametrize(
    ("headers", "body", "error"),
    [
        (_CHUNKED, b"400\r\n" + bytes(1024) + b"\r\n", TransientTransportError),
        (_CHUNKED, b"BAD!\r\n", ProtocolError),
        (_TAR + "Content-Length: 1025", bytes(1024), TransientTransportError),
    ],
)
def test_interrupted_archive(
    client: Client, send: MagicMock, headers: str, body: bytes, error: type[Exception]
) -> None:
    """Even two complete tar end blocks cannot establish HTTP completion."""
    send.return_value = _response(headers, body)
    stream = client.files.archive("/a")
    if error is TransientTransportError:
        assert next(stream) == bytes(1024)
    with pytest.raises(error):
        next(stream)
    assert send.return_value.closed
    assert list(stream) == []
    send.assert_called_once()


def test_early_exit(client: Client, send: MagicMock) -> None:
    """Discard unread chunks without waiting for HTTP completion."""
    send.return_value = _response(_CHUNKED, b"1\r\nx\r\n")
    with client.files.archive("/a") as stream:
        assert next(stream) == b"x"
    assert send.call_args.args[1] == "/v1/files/archive?path=%2Fa"
    assert send.return_value.closed
    assert list(stream) == []


def test_cancel_archive(client: Client, send: MagicMock) -> None:
    """A failed close must not replace cancellation."""
    response = _response(_TAR + "Content-Length: 1", b"x")
    send.return_value = response
    with (
        patch.object(response, "close", side_effect=ConnectionResetError) as close,
        pytest.raises(KeyboardInterrupt),
        client.files.archive("/a"),
    ):
        raise KeyboardInterrupt
    close.assert_called_once()
    response.close()
