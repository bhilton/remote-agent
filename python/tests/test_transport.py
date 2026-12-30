"""Exercise request, response and lifecycle rules without a live agent."""

import errno
import json
import pickle
import socket
import ssl
from collections.abc import Iterator
from concurrent.futures import ThreadPoolExecutor
from io import BytesIO
from pathlib import Path
from threading import Barrier
from typing import Any
from unittest.mock import MagicMock, patch

import pytest
from urllib3 import HTTPResponse, exceptions

import remote_agent
from remote_agent import (
    AgentConnectionError,
    AgentError,
    AgentInfo,
    AgentTimeoutError,
    CapturedOutput,
    Client,
    ConfigurationError,
    ProtocolError,
    StartRequest,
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
        # A blocking pool with one idle slot would serialize inspection behind a wait.
        assert transport._pool.block is False
        assert transport._pool.timeout.connect_timeout == 3
        assert transport._pool.timeout.read_timeout == 5
    finally:
        transport.close()


def test_inspect(pool: MagicMock) -> None:
    """Send exactly one request without retries or redirects."""
    pool.urlopen.return_value = _reply(b'{"version":"1"}')
    assert _transport().inspect() == {"version": "1"}
    pool.urlopen.assert_called_once_with(
        "GET",
        "/v1/agent",
        body=None,
        headers=None,
        retries=False,
        redirect=False,
        preload_content=False,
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


def _connection_failure(cause: OSError) -> exceptions.NewConnectionError:
    error = exceptions.NewConnectionError(MagicMock(), "failed")
    error.__cause__ = cause
    return error


@pytest.mark.parametrize(
    ("failure", "expected"),
    [
        (exceptions.NewConnectionError(MagicMock(), "failed"), TransportError),
        (_connection_failure(ConnectionRefusedError()), AgentConnectionError),
        (
            _connection_failure(socket.gaierror(socket.EAI_AGAIN, "dns")),
            AgentConnectionError,
        ),
        (
            _connection_failure(socket.gaierror(socket.EAI_NONAME, "dns")),
            TransportError,
        ),
        (
            _connection_failure(OSError(errno.ENETUNREACH, "network")),
            AgentConnectionError,
        ),
        (OSError(errno.EHOSTUNREACH, "host"), AgentConnectionError),
        (OSError(errno.ENETDOWN, "network"), AgentConnectionError),
        (OSError(errno.EACCES, "denied"), TransportError),
        (
            exceptions.ProtocolError("lost", ConnectionResetError()),
            AgentConnectionError,
        ),
        (
            exceptions.ProtocolError(
                "Connection aborted.",
                ConnectionAbortedError(10053, "connection aborted"),
            ),
            AgentConnectionError,
        ),
        (ConnectionAbortedError(), AgentConnectionError),
        (BrokenPipeError(), AgentConnectionError),
        (exceptions.ProtocolError("lost", TimeoutError()), AgentTimeoutError),
        (ssl.SSLEOFError(), AgentConnectionError),
        (exceptions.SSLError(ssl.SSLEOFError()), AgentConnectionError),
        (exceptions.SSLError(ssl.SSLCertVerificationError()), TLSError),
        (exceptions.ProtocolError("failed", ssl.SSLError()), TLSError),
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
    assert type(exc.value) is expected
    assert exc.value.__cause__ is failure
    received = pickle.loads(pickle.dumps(exc.value))
    assert type(received) is expected and received.args == exc.value.args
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


@pytest.fixture
def client(pool: MagicMock) -> Iterator[Client]:
    """Use the scripted pool for all operations on one client."""
    with Client(
        "https://target", ca=Path("ca"), cert=Path("cert"), key=Path("key")
    ) as agent:
        yield agent


def _process_reply(status: int = 200, **fields: object) -> HTTPResponse:
    process = {
        "id": "p",
        "state": "accepted",
        "accepted_at": "2026-12-01T00:00:00Z",
        "argv": ["example"],
        "capture": {},
        "stdout": {"size": 0},
        "stderr": {"size": 0},
        "labels": {},
        "grace_seconds": 1,
        "leftover_children": "stop",
        "leftover_children_stopped": 0,
        **fields,
    }
    return _reply(json.dumps(process).encode(), status)


def _request() -> StartRequest:
    return StartRequest(
        request_id="request", expected_instance_id="instance", argv=["example"]
    )


def test_start_replay(client: Client, pool: MagicMock) -> None:
    """Changing response preferences on replay must leave the body untouched."""
    empty = {"size": 0, "data": "", "more": False}
    pool.urlopen.side_effect = [
        _process_reply(201, request_id="request"),
        _process_reply(request_id="request", stdout=empty, stderr=empty),
    ]
    request = _request()
    assert client.processes.start(request).id == "p"
    replay = client.processes.start(request, wait_seconds=0, include_output=True)
    assert isinstance(replay.stdout, CapturedOutput) and replay.stdout.data == b""
    first, second = pool.urlopen.call_args_list
    assert first.args == ("POST", "/v1/processes")
    assert second.args == (
        "POST",
        "/v1/processes?wait=finished&timeout=0&include_output=true",
    )
    assert first.kwargs == second.kwargs
    assert first.kwargs["headers"] == {"Content-Type": "application/json"}
    assert json.loads(first.kwargs["body"])["expected_instance_id"] == "instance"


@pytest.mark.parametrize("operation", ["start", "get", "wait"])
def test_partial_capture(client: Client, pool: MagicMock, operation: str) -> None:
    """A bad stream cannot hide acceptance or trigger a second request."""
    pool.urlopen.return_value = _process_reply(
        201 if operation == "start" else 200,
        request_id="request",
        stdout={"size": 1, "data": "YQ==", "more": False},
        stderr={"size": 3},
    )
    if operation == "start":
        result = client.processes.start(_request(), include_output=True)
    elif operation == "get":
        result = client.processes.get("p", include_output=True)
    else:
        result = client.processes.wait("p", include_output=True)
    pool.urlopen.assert_called_once()
    assert (
        result.id == "p"
        and result.request_id == "request"
        and result.state == "accepted"
    )
    assert result.stdout == CapturedOutput(size=1, data=b"a", more=False)
    assert isinstance(result.stderr, remote_agent.InvalidOutput)


def test_identity_with_bad_output(client: Client, pool: MagicMock) -> None:
    """Only an identified process can supply a partial snapshot."""
    pool.urlopen.side_effect = [
        _process_reply(request_id="other", stdout=None),
        _process_reply(id="other", stderr=None),
    ]
    with pytest.raises(ProtocolError, match="different request ID"):
        client.processes.start(_request())
    with pytest.raises(ProtocolError, match="different process ID"):
        client.processes.get("p")


def test_lost_start(client: Client, pool: MagicMock) -> None:
    """A lost response cannot rule out execution."""
    pool.urlopen.side_effect = exceptions.ProtocolError("lost response")
    with pytest.raises(TransportError):
        client.processes.start(_request())
    pool.urlopen.assert_called_once()
    options = pool.urlopen.call_args.kwargs
    assert options["retries"] is False and options["redirect"] is False


def test_lookup(client: Client, pool: MagicMock) -> None:
    """Allow anonymous requests and encode opaque IDs as a single segment."""
    identifier = "a/b?#%"
    empty = {"size": 0, "data": "", "more": False}
    pool.urlopen.side_effect = [
        _process_reply(id=identifier),
        _process_reply(stdout=empty, stderr=empty),
        _process_reply(),
        _process_reply(),
        _process_reply(stdout=empty, stderr=empty),
    ]
    assert client.processes.get(identifier).request_id is None
    assert client.processes.wait("p", include_output=True).state == "accepted"
    client.processes.wait("p", timeout_seconds=0)
    client.processes.get("p", wait_seconds=3600)
    client.processes.get("p", include_output=True)
    assert [call.args for call in pool.urlopen.call_args_list] == [
        ("GET", "/v1/processes/a%2Fb%3F%23%25"),
        ("GET", "/v1/processes/p?wait=finished&timeout=20&include_output=true"),
        ("GET", "/v1/processes/p?wait=finished&timeout=0"),
        ("GET", "/v1/processes/p?wait=finished&timeout=3600"),
        ("GET", "/v1/processes/p?include_output=true"),
    ]
    for call in pool.urlopen.call_args_list:
        assert "timeout" not in call.kwargs


@pytest.mark.parametrize("value", [-1, 3601, True, 1.5, "1"])
def test_invalid_wait(client: Client, pool: MagicMock, value: Any) -> None:
    """Check the same wait range on each call before any I/O."""
    with pytest.raises(ConfigurationError):
        client.processes.get("p", wait_seconds=value)
    with pytest.raises(ConfigurationError):
        client.processes.start(_request(), wait_seconds=value)
    with pytest.raises(ConfigurationError):
        client.processes.wait("p", timeout_seconds=value)
    pool.urlopen.assert_not_called()


@pytest.mark.parametrize("identifier", ["", ".", "..", "\ud800", None])
def test_invalid_process_id(client: Client, pool: MagicMock, identifier: Any) -> None:
    """Dot segments would change the URL path even after quoting."""
    with pytest.raises(ConfigurationError):
        client.processes.get(identifier)
    pool.urlopen.assert_not_called()


def test_invalid_options(client: Client, pool: MagicMock) -> None:
    """Reject an unbounded wait or ambiguous output preference."""
    with pytest.raises(ConfigurationError):
        client.processes.wait("p", timeout_seconds=None)  # type: ignore[arg-type]
    with pytest.raises(ConfigurationError):
        client.processes.get("p", include_output=1)  # type: ignore[arg-type]
    with pytest.raises(ConfigurationError):
        client.processes.start({})  # type: ignore[arg-type]
    pool.urlopen.assert_not_called()


@pytest.mark.parametrize(
    ("status", "fields"),
    [
        pytest.param(202, {"request_id": "request"}, id="unexpected-status"),
        pytest.param(201, {}, id="missing-request-id"),
        pytest.param(200, {"request_id": "wrong"}, id="wrong-request-id"),
    ],
)
def test_unexpected_start(
    client: Client, pool: MagicMock, status: int, fields: dict[str, str]
) -> None:
    """Both new and repeated starts must echo the request ID."""
    pool.urlopen.return_value = _process_reply(status, **fields)
    with pytest.raises(ProtocolError):
        client.processes.start(_request())


@pytest.mark.parametrize(
    ("status", "identifier"),
    [
        pytest.param(201, "p", id="unexpected-status"),
        pytest.param(200, "other", id="wrong-process-id"),
    ],
)
def test_unexpected_lookup(
    client: Client, pool: MagicMock, status: int, identifier: str
) -> None:
    """A lookup requires status 200 and the requested process ID."""
    pool.urlopen.return_value = _process_reply(status, id=identifier)
    with pytest.raises(ProtocolError):
        client.processes.get("p")


def test_response_limits(client: Client, pool: MagicMock) -> None:
    """Limit reads even when a faulty server omits Content-Length."""
    response = pool.urlopen.return_value
    response.chunked = False
    response.status = 200
    response.read.return_value = b"{}"
    with pytest.raises(ProtocolError):
        client.processes.get("p")
    response.read.assert_called_once_with((50 << 20) + 1)
    with pytest.raises(ProtocolError):
        client.inspect()
    response.read.assert_called_with((16 << 20) + 1)


def test_inspect_during_wait(client: Client, pool: MagicMock) -> None:
    """An outstanding wait must leave room for a separate inspection."""
    pending = Barrier(2, timeout=5)

    def reply(method: str, path: str, **kwargs: object) -> HTTPResponse:
        pending.wait()
        if path == "/v1/agent":
            return _reply(b'{"version":"1","os":"linux","arch":"arm64"}')
        return _process_reply()

    pool.urlopen.side_effect = reply
    with ThreadPoolExecutor(max_workers=1) as executor:
        wait = executor.submit(client.processes.wait, "p")
        assert client.inspect().version == "1"
        assert wait.result().id == "p"
