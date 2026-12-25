"""Exercise request, response and lifecycle rules without a live agent."""

import json
import ssl
from collections.abc import Iterator
from concurrent.futures import ThreadPoolExecutor
from io import BytesIO
from pathlib import Path
from threading import Barrier
from unittest.mock import MagicMock, patch

import pytest
from urllib3 import HTTPResponse, exceptions

from remote_agent import (
    AgentConnectionError,
    AgentError,
    AgentInfo,
    AgentTimeoutError,
    Client,
    ConfigurationError,
    ProtocolError,
    TLSError,
    TransportError,
)
from remote_agent._transport import Transport


def _transport(origin: str = "https://target:8443", timeout: float = 3) -> Transport:
    return Transport(
        origin,
        ca=Path("ca"),
        cert=Path("certificate"),
        key=Path("key"),
        connect_timeout=timeout,
        read_timeout=5,
    )


@pytest.mark.parametrize(
    "origin",
    [
        "http://target",
        "https://",
        "https://target:",
        "https://target:0",
        "https://target:65536",
        "https://target/agent",
        "https://target?",
        "https://target#",
        "https://[::",
        "https://u:password@target",
        " https://target",
        "https://tar\nget",
        "https://target\\other",
    ],
)
def test_invalid_origin(origin: str) -> None:
    """Reject ambiguous origins before reading credentials."""
    with pytest.raises(ConfigurationError, match="HTTPS") as exc:
        _transport(origin)
    assert "password" not in str(exc.value)


def test_pool_rejects_host() -> None:
    """The pool normalizes hosts more strictly than urlsplit."""
    with (
        patch("remote_agent._transport.tls_context"),
        pytest.raises(ConfigurationError, match="HTTPS"),
    ):
        _transport("https://bad%")


@pytest.mark.parametrize("timeout", [0, -1, True, float("nan"), float("inf"), 1e300])
def test_invalid_timeout(timeout: float) -> None:
    """Require finite positive timeouts before reading credentials."""
    with pytest.raises(ConfigurationError, match="timeout"):
        _transport(timeout=timeout)


def _reply(body: bytes, status: int = 200) -> HTTPResponse:
    return HTTPResponse(body=BytesIO(body), status=status, preload_content=False)


@pytest.fixture
def pool() -> Iterator[MagicMock]:
    """Script the HTTP boundary, leaving JSON decoding and errors intact."""
    with (
        patch("remote_agent._transport.tls_context"),
        patch("remote_agent._transport.HTTPSConnectionPool") as create,
    ):
        yield create.return_value


def test_timeouts() -> None:
    """Keep the connect deadline independent of the read deadline."""
    with patch("remote_agent._transport.tls_context"):
        transport = _transport()
    try:
        assert transport._pool.timeout.connect_timeout == 3
        assert transport._pool.timeout.read_timeout == 5
    finally:
        transport.close()


def test_inspect(pool: MagicMock) -> None:
    """Send exactly one request without retries or redirects."""
    pool.urlopen.return_value = _reply(b'{"version":"1"}')
    assert _transport().inspect() == {"version": "1"}
    pool.urlopen.assert_called_once_with(
        "GET", "/v1/agent", retries=False, redirect=False, preload_content=False
    )


def test_inspection_document(pool: MagicMock) -> None:
    """Keep the example's complete response and typed snapshot from one request."""
    identity = {"os": "linux", "arch": "arm64"}
    expected = {
        **identity,
        "version": "2",
        "request_index_complete": False,
        "future": {"observations": [None, False]},
    }
    pool.urlopen.side_effect = [
        _reply(json.dumps({**identity, "version": "1"}).encode()),
        _reply(json.dumps(expected).encode()),
    ]
    with Client(
        "https://target", ca=Path("ca"), cert=Path("cert"), key=Path("key")
    ) as client:
        assert client.inspect().version == "1"
        info, document = client._inspect_document()
        assert pool.urlopen.call_count == 2
        assert document == expected
        document.clear()
        assert info == AgentInfo(
            os="linux", arch="arm64", version="2", request_index_complete=False
        )
    pool.close.assert_called_once_with()


def test_concurrent_requests(pool: MagicMock) -> None:
    """One pending request must allow another to make progress."""
    both = Barrier(2, timeout=5)

    def reply(*args: object, **kwargs: object) -> HTTPResponse:
        both.wait()
        return _reply(b"{}")

    pool.urlopen.side_effect = reply
    transport = _transport()
    with ThreadPoolExecutor(max_workers=2) as executor:
        pending = executor.submit(transport.inspect)
        assert transport.inspect() == {}
        assert pending.result() == {}


def test_closed() -> None:
    """The real pool must refuse new requests after repeated closure."""
    with patch("remote_agent._transport.tls_context"):
        transport = _transport("https://[::1]/")
    transport.close()
    transport.close()
    with pytest.raises(ConfigurationError, match="closed"):
        transport.inspect()


@pytest.mark.parametrize(
    ("failure", "expected"),
    [
        (exceptions.NewConnectionError(MagicMock(), "failed"), AgentConnectionError),
        (exceptions.LocationParseError("a..b"), ConfigurationError),
        (exceptions.ConnectTimeoutError(), AgentTimeoutError),
        (exceptions.ReadTimeoutError(MagicMock(), "/", "timeout"), AgentTimeoutError),
        (exceptions.ProtocolError("disconnected"), TransportError),
        (exceptions.SSLError(), TLSError),
        (ssl.SSLError(), TLSError),
    ],
)
def test_failure(
    pool: MagicMock, failure: Exception, expected: type[Exception]
) -> None:
    """Translate connection failures without swallowing their cause."""
    pool.urlopen.side_effect = failure
    with pytest.raises(expected) as exc:
        _transport().inspect()
    assert exc.value.__cause__ is failure
    assert pool.urlopen.call_count == 1


def test_agent_error(pool: MagicMock) -> None:
    """Keep the diagnostic even for an error code added later."""
    pool.urlopen.return_value = _reply(
        b'{"error":{"code":"future","message":"detail","extra":1}}', 503
    )
    with pytest.raises(AgentError) as exc:
        _transport().inspect()
    error = exc.value
    assert (error.status, error.code, error.message) == (503, "future", "detail")


@pytest.mark.parametrize(
    ("status", "body"),
    [
        (302, b"{}"),
        (200, b"\xff"),
        (200, b"{"),
        (200, b'[{"version":"1","os":"linux","arch":"arm64"}]'),
        (500, b"{}"),
        (503, b'{"error":{"code":1,"message":"detail"}}'),
        (500, b'{"error":{"code":"internal"}}'),
    ],
)
def test_invalid_response(pool: MagicMock, status: int, body: bytes) -> None:
    """Malformed responses and redirects are protocol failures."""
    pool.urlopen.return_value = _reply(body, status)
    with pytest.raises(ProtocolError):
        _transport().inspect()
    assert pool.urlopen.call_count == 1


def test_oversize(pool: MagicMock) -> None:
    """Reject a reply that exceeds the bound even if it is valid JSON."""
    response = _reply(b"{}   ")
    pool.urlopen.return_value = response
    with patch("remote_agent._transport._MAX_JSON", 3), pytest.raises(ProtocolError):
        _transport().inspect()
    assert response.closed


def test_interrupted_read(pool: MagicMock) -> None:
    """A timeout during body processing must close the interrupted response."""
    response = _reply(b"{}")
    pool.urlopen.return_value = response
    with (
        patch.object(response, "read", side_effect=TimeoutError),
        pytest.raises(AgentTimeoutError),
    ):
        _transport().inspect()
    assert response.closed
