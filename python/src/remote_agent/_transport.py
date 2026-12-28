"""Single-attempt HTTPS requests to one assigned agent."""

import json
import ssl
from collections.abc import Iterator
from contextlib import contextmanager
from pathlib import Path
from threading import TIMEOUT_MAX, Lock
from urllib.parse import urlsplit

from urllib3 import HTTPSConnectionPool, Timeout, exceptions
from urllib3.response import BaseHTTPResponse

from ._tls import tls_context
from .errors import (
    AgentConnectionError,
    AgentError,
    AgentTimeoutError,
    ConfigurationError,
    ProtocolError,
    TLSError,
    TransportError,
)

_MAX_JSON = 16 << 20
# One accepted process can exceed the ordinary page budget (ADR 0039).
_MAX_PROCESS = 50 << 20


def _origin(value: str) -> tuple[str, int | None]:
    try:
        origin = urlsplit(value)
        port = origin.port
    except ValueError as exc:
        raise ConfigurationError("invalid HTTPS origin") from exc
    if (
        origin.scheme != "https"
        or not origin.hostname
        or origin.username is not None
        or origin.path not in ("", "/")
        or port == 0
        or origin.netloc.endswith(":")
        # urlsplit strips tabs and newlines and accepts empty queries/fragments.
        or any(c.isspace() or not c.isprintable() or c in "?#\\" for c in value)
    ):
        raise ConfigurationError("expected an HTTPS origin")
    return origin.hostname, port


def _pool(
    origin: str,
    *,
    ca: Path,
    cert: Path,
    key: Path,
    connect_timeout: float,
    read_timeout: float,
) -> HTTPSConnectionPool:
    host, port = _origin(origin)
    for timeout in (connect_timeout, read_timeout):
        # Even finite values can overflow the socket's native time type.
        if isinstance(timeout, bool) or not 0 < timeout <= TIMEOUT_MAX:
            raise ConfigurationError(
                f"timeouts must be positive and at most {TIMEOUT_MAX} seconds"
            )
    # urllib3 validates host syntax both here and when opening the socket.
    try:
        return HTTPSConnectionPool(
            host,
            port=port,
            ssl_context=tls_context(ca, cert, key),
            assert_hostname=False,
            timeout=Timeout(connect=connect_timeout, read=read_timeout),
            block=False,
        )
    except exceptions.LocationParseError as exc:
        raise ConfigurationError("invalid HTTPS origin") from exc


class Transport:
    """Own the connection pool for one client."""

    def __init__(
        self,
        origin: str,
        *,
        ca: Path,
        cert: Path,
        key: Path,
        connect_timeout: float,
        read_timeout: float,
    ) -> None:
        # Pool closure checks and detaches its queue in separate steps.
        self._close_lock = Lock()
        self._pool = _pool(
            origin,
            ca=ca,
            cert=cert,
            key=key,
            connect_timeout=connect_timeout,
            read_timeout=read_timeout,
        )

    def close(self) -> None:
        """Discard idle connections and refuse further requests."""
        with self._close_lock:
            self._pool.close()

    def inspect(self) -> dict[str, object]:
        """Fetch one JSON description without retrying or following redirects."""
        _, reply = self._request("GET", "/v1/agent", _MAX_JSON)
        return _object(reply)

    def process(self, path: str, body: bytes | None = None) -> dict[str, object]:
        """Submit a start body or look up one process."""
        if body is None:
            _, reply = self._request("GET", path, _MAX_PROCESS)
        else:
            _, reply = self._request("POST", path, _MAX_PROCESS, (200, 201), body)
        return _object(reply)

    def stop(self, path: str) -> tuple[int, dict[str, object]]:
        """Keep the status to distinguish an accepted stop from a finished process."""
        status, reply = self._request("POST", path, _MAX_PROCESS, (200, 202), b"{}")
        return status, _object(reply)

    def process_page(self, path: str) -> dict[str, object]:
        """Allow a page above the ordinary byte budget only for a singleton."""
        _, reply = self._request("GET", path, _MAX_PROCESS)
        data = _object(reply)
        items = data.get("processes")
        if len(reply) > _MAX_JSON and (not isinstance(items, list) or len(items) != 1):
            raise ProtocolError("process page exceeds 16 MiB")
        return data

    def remove(self, path: str) -> None:
        """Require an empty HTTP 204 response for removal."""
        _, reply = self._request("DELETE", path, _MAX_JSON, (204,))
        if reply:
            raise ProtocolError("unexpected body in removal response")

    def _request(
        self,
        method: str,
        path: str,
        limit: int,
        success: tuple[int, ...] = (200,),
        body: bytes | None = None,
    ) -> tuple[int, bytes]:
        with transport_errors(), self._open(method, path, body) as response:
            return _reply(response, limit, success)

    def output(self, path: str) -> BaseHTTPResponse:
        """Hand ownership of a successful response to the output reader."""
        with transport_errors():
            response = self._open("GET", path, None)
            if response.status != 200:
                with response:
                    if not 400 <= response.status < 600:
                        raise ProtocolError(
                            f"unexpected HTTP {response.status} response"
                        )
                    _reply(response, _MAX_JSON, ())
            return response

    def _open(self, method: str, path: str, body: bytes | None) -> BaseHTTPResponse:
        return self._pool.urlopen(
            method,
            path,
            body=body,
            headers={"Content-Type": "application/json"} if body is not None else None,
            retries=False,
            redirect=False,
            preload_content=False,
        )


@contextmanager
def transport_errors() -> Iterator[None]:
    """Translate failures only around the client's own network operations."""
    try:
        yield
    except exceptions.InvalidHeader as exc:
        raise ProtocolError("invalid response header") from exc
    except exceptions.LocationParseError as exc:
        raise ConfigurationError("invalid HTTPS origin") from exc
    except exceptions.ClosedPoolError as exc:
        raise ConfigurationError("client is closed") from exc
    except (exceptions.SSLError, ssl.SSLError) as exc:
        raise TLSError("agent TLS verification or handshake failed") from exc
    # urllib3 derives NewConnectionError from ConnectTimeoutError.
    except exceptions.NewConnectionError as exc:
        raise AgentConnectionError("cannot connect to agent") from exc
    except (exceptions.TimeoutError, TimeoutError) as exc:
        raise AgentTimeoutError("agent request timed out") from exc
    except (exceptions.HTTPError, OSError) as exc:
        raise TransportError("agent request failed") from exc


def _reply(
    response: BaseHTTPResponse, limit: int, success: tuple[int, ...]
) -> tuple[int, bytes]:
    status = response.status
    # One byte suffices to disprove an empty removal response.
    reply = response.read(1 if status == 204 else limit + 1)
    if len(reply) > limit:
        raise ProtocolError(f"response exceeds {limit} bytes")
    if status in success:
        return status, reply
    if 400 <= status < 600:
        match _object(reply):
            case {"error": {"code": str(code), "message": str(message)}}:
                raise AgentError(status, code, message)
    raise ProtocolError(f"unexpected HTTP {status} response")


def _object(reply: bytes) -> dict[str, object]:
    try:
        data = json.loads(reply.decode("utf-8"))
    except (ValueError, RecursionError) as exc:
        raise ProtocolError("invalid JSON response") from exc
    if not isinstance(data, dict):
        raise ProtocolError("expected a JSON object")
    return data
