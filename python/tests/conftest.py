"""Shared fixtures for scripted client requests."""

import http.client
from collections.abc import Iterator
from io import BytesIO
from pathlib import Path
from unittest.mock import MagicMock, patch

import pytest
from urllib3 import HTTPHeaderDict, HTTPResponse

from remote_agent import Client


@pytest.fixture
def send() -> Iterator[MagicMock]:
    """Substitute only the HTTPS exchange, preserving transport validation."""
    with patch("urllib3.HTTPSConnectionPool.urlopen") as send:
        yield send


@pytest.fixture
def client(send: MagicMock) -> Iterator[Client]:
    """Share one connection pool across calls in a test."""
    with (
        patch("remote_agent._transport.tls_context"),
        Client(
            "https://target", ca=Path("ca"), cert=Path("cert"), key=Path("key")
        ) as agent,
    ):
        yield agent


def http_response(
    status: int,
    body: bytes,
    framing: str = "Transfer-Encoding: chunked",
    *,
    method: str = "POST",
) -> HTTPResponse:
    """Parse a wire response with repeated headers preserved for validation."""
    sock = MagicMock()
    sock.makefile.return_value = BytesIO(
        f"HTTP/1.1 {status} Test\r\n{framing}\r\n\r\n".encode() + body
    )
    raw = http.client.HTTPResponse(sock, method=method)
    raw.begin()
    return HTTPResponse(
        body=raw,
        headers=HTTPHeaderDict(raw.getheaders()),
        status=status,
        original_response=raw,
        preload_content=False,
    )
