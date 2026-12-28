"""Single-attempt HTTPS requests to one assigned agent."""

import json
import ssl
from pathlib import Path
from threading import TIMEOUT_MAX, Lock
from urllib.parse import urlsplit

from urllib3 import HTTPSConnectionPool, Timeout, exceptions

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
        return self._json("/v1/agent", _MAX_JSON)

    def process(self, path: str, body: bytes | None = None) -> dict[str, object]:
        """Submit a start body or look up one process."""
        return self._json(path, _MAX_PROCESS, body)

    def _json(
        self, path: str, limit: int, body: bytes | None = None
    ) -> dict[str, object]:
        post = body is not None
        try:
            with self._pool.urlopen(
                "POST" if post else "GET",
                path,
                body=body,
                headers={"Content-Type": "application/json"} if post else None,
                retries=False,
                redirect=False,
                preload_content=False,
            ) as response:
                status = response.status
                reply = response.read(limit + 1)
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

        if len(reply) > limit:
            raise ProtocolError(f"response exceeds {limit} bytes")
        try:
            data = json.loads(reply.decode("utf-8"))
        except (ValueError, RecursionError) as exc:
            raise ProtocolError(f"invalid JSON in HTTP {status} response") from exc
        if status == 200 or (post and status == 201):
            if not isinstance(data, dict):
                raise ProtocolError("expected a JSON object")
            return data
        if 400 <= status < 600:
            match data:
                case {"error": {"code": str(code), "message": str(message)}}:
                    raise AgentError(status, code, message)
        raise ProtocolError(f"unexpected HTTP {status} response")
