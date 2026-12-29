"""Single-attempt HTTPS requests to one assigned agent."""

import errno
import json
import re
import socket
import ssl
from collections.abc import Iterator
from contextlib import contextmanager, suppress
from http.client import HTTPException, IncompleteRead
from pathlib import Path
from threading import TIMEOUT_MAX, Lock
from typing import Never, TypedDict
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
    RemoteAgentError,
    TLSError,
    TransportError,
)

_NETWORK_ERRORS = (exceptions.HTTPError, HTTPException, OSError)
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


class _RequestOptions(TypedDict, total=False):
    timeout: Timeout


def _validate_timeout(timeout: float) -> None:
    # Even finite values can overflow the socket's native time type.
    if (
        isinstance(timeout, bool)
        or not isinstance(timeout, (int, float))
        or not 0 < timeout <= TIMEOUT_MAX
    ):
        raise ConfigurationError(
            f"timeouts must be positive and at most {TIMEOUT_MAX} seconds"
        )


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
    _validate_timeout(connect_timeout)
    _validate_timeout(read_timeout)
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
        self._connect_timeout = connect_timeout
        self._read_timeout = read_timeout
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
        return self.get_json("/v1/agent")

    def get_json(self, path: str) -> dict[str, object]:
        """Read one bounded JSON object from a successful HTTP 200 response."""
        _, reply = self._request("GET", path, _MAX_JSON)
        return _object(reply)

    def file_metadata(
        self, path: str, *, read_timeout: float | None = None
    ) -> dict[str, object]:
        """Read a stat or checksum record used to verify a transfer."""
        with transport_errors():
            response = self._open("GET", path, None, read_timeout=read_timeout)
            _, reply = _reply(response, _MAX_JSON, (200,), file_metadata=True)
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

    def mkdir(self, path: str, *, exclusive: bool) -> tuple[int, dict[str, object]]:
        """Keep the creation status and require a fresh directory when exclusive."""
        body = b'{"exclusive":true}' if exclusive else b"{}"
        success = (201,) if exclusive else (200, 201)
        status, reply = self._request("POST", path, _MAX_JSON, success, body)
        return status, _object(reply)

    def upload(
        self, path: str, body: Iterator[bytes], size: int
    ) -> tuple[int, dict[str, object]]:
        """Send one fixed-length binary body and keep the creation status."""
        headers = {
            "Content-Type": "application/octet-stream",
            "Content-Length": str(size),
        }
        with transport_errors():
            response = self._open("PUT", path, body, headers)
            status, reply = _reply(response, _MAX_JSON, (200, 201), file_metadata=True)
        return status, _object(reply)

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
        headers = {"Content-Type": "application/json"} if body is not None else None
        with transport_errors():
            response = self._open(method, path, body, headers)
            return _reply(response, limit, success)

    def open_binary(self, path: str) -> BaseHTTPResponse:
        """Hand ownership of a successful response to the stream reader."""
        with transport_errors():
            response = self._open("GET", path, None)
            if response.status != 200:
                _reply(response, _MAX_JSON, ())
            return response

    def open_live(
        self, path: str, media: str, heartbeat: int | None, read_timeout: float | None
    ) -> BaseHTTPResponse:
        """Open one cancellable response without reusing its socket afterwards."""
        timeout = self._read_timeout if read_timeout is None else read_timeout
        _validate_timeout(timeout)
        if heartbeat is not None and timeout <= heartbeat:
            raise ConfigurationError(
                f"read_timeout ({timeout}) must exceed heartbeat_seconds ({heartbeat})"
            )
        # urllib3 can release a connection during a read, before cancellation
        # and delivery have settled which one won.
        headers = {"Connection": "close", "Accept": media}
        with transport_errors():
            response = self._open("GET", path, None, headers, read_timeout)
            if response.status != 200:
                # A proxy may send a live stream even on an error status.
                # A comma, including a joined duplicate, makes the type ambiguous.
                content_type = response.headers.get("Content-Type", "").strip().lower()
                encoding = response.headers.get("Content-Encoding", "identity")
                if (
                    400 <= response.status < 600
                    and re.fullmatch(
                        r'application/json(?:[ \t]*;[ \t]*charset=(?:utf-8|"utf-8"))?',
                        content_type,
                    )
                    and encoding.strip().lower() == "identity"
                ):
                    _reply(response, _MAX_JSON, ())
                with suppress(*_NETWORK_ERRORS):
                    response.close()
                raise ProtocolError(f"unexpected HTTP {response.status} response")
            return response

    def _open(
        self,
        method: str,
        path: str,
        body: bytes | Iterator[bytes] | None,
        headers: dict[str, str] | None = None,
        read_timeout: float | None = None,
    ) -> BaseHTTPResponse:
        options: _RequestOptions = {}
        if read_timeout is not None:
            _validate_timeout(read_timeout)
            options["timeout"] = Timeout(
                connect=self._connect_timeout, read=read_timeout
            )
        return self._pool.urlopen(
            method,
            path,
            body=body,
            headers=headers,
            retries=False,
            redirect=False,
            preload_content=False,
            **options,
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
    except _NETWORK_ERRORS as exc:
        raise _failure(exc) from exc


def _failure(error: BaseException) -> RemoteAgentError:
    if isinstance(error, exceptions.ProtocolError):
        # Between chunks urllib3 signals EOF only with this diagnostic.
        if error.args == ("Response ended prematurely",):
            return AgentConnectionError("agent response ended prematurely")
        if error.args and isinstance(error.args[-1], BaseException):
            error = error.args[-1]
    # NewConnectionError inherits ConnectTimeoutError even for permanent DNS errors.
    if isinstance(error, exceptions.NewConnectionError):
        if error.__cause__ is None:
            return TransportError("cannot connect to agent")
        error = error.__cause__
    if isinstance(error, (exceptions.SSLError, ssl.SSLError)):
        if isinstance(error, ssl.SSLEOFError) or (
            isinstance(error, exceptions.SSLError)
            and error.args
            and isinstance(error.args[0], ssl.SSLEOFError)
        ):
            return AgentConnectionError("unexpected TLS EOF")
        return TLSError("agent TLS verification or handshake failed")
    if isinstance(error, (exceptions.TimeoutError, TimeoutError)):
        return AgentTimeoutError("agent request timed out")
    # InvalidChunkLength is also an IncompleteRead.
    if isinstance(error, exceptions.InvalidChunkLength):
        return ProtocolError("invalid HTTP chunk length")
    if isinstance(error, socket.gaierror):
        if error.errno != socket.EAI_AGAIN:
            return TransportError("cannot resolve agent host")
        return AgentConnectionError("temporary agent name resolution failure")
    if isinstance(error, (ConnectionError, IncompleteRead)) or (
        isinstance(error, OSError)
        and error.errno in (errno.ENETUNREACH, errno.EHOSTUNREACH, errno.ENETDOWN)
    ):
        return AgentConnectionError("agent connection failed")
    return TransportError("agent request failed")


def _check_metadata_headers(response: BaseHTTPResponse) -> None:
    # urllib3 joins repeated headers with commas, even after media parameters.
    media = response.headers.get("Content-Type", "")
    if (
        "," in media
        or media.partition(";")[0].strip().lower() != "application/json"
        or response.headers.get("Content-Encoding", "identity").strip().lower()
        != "identity"
    ):
        raise ProtocolError("expected unencoded application/json file metadata")


def _reply(
    response: BaseHTTPResponse,
    limit: int,
    success: tuple[int, ...],
    *,
    file_metadata: bool = False,
) -> tuple[int, bytes]:
    status = response.status
    try:
        if status not in success:
            _unexpected_status(response, limit)
        if file_metadata:
            _check_metadata_headers(response)
            limit = 1 << 20
        reply = _read(response, limit)
    except BaseException:
        with suppress(*_NETWORK_ERRORS):
            response.close()
        raise
    response.close()
    return status, reply


def _unexpected_status(response: BaseHTTPResponse, limit: int) -> Never:
    status = response.status
    diagnostic = f"unexpected HTTP {status} response"
    if 400 <= status < 600:
        try:
            data = _object(_read(response, limit))
        except (ProtocolError, *_NETWORK_ERRORS) as exc:
            # A broken error body cannot turn a refusal into an outage.
            raise ProtocolError(diagnostic) from exc
        match data:
            case {"error": {"code": str(code), "message": str(message)}}:
                raise AgentError(status, code, message)
    raise ProtocolError(diagnostic)


def _read(response: BaseHTTPResponse, limit: int) -> bytes:
    if response.status == 204:
        return response.read(1)
    if response.chunked:
        # read() collapses malformed chunk lengths and disconnects into IncompleteRead.
        body = bytearray()
        try:
            for chunk in response.read_chunked(
                min(65536, limit + 1), decode_content=True
            ):
                if len(body) + len(chunk) > limit:
                    raise ProtocolError(f"response exceeds {limit} bytes")
                body.extend(chunk)
        except exceptions.ProtocolError as exc:
            # An interrupted chunk can already prove oversize, but its partial
            # bytes are still encoded and the limit applies to decoded JSON.
            cause = exc.args[-1] if exc.args else None
            if (
                isinstance(cause, IncompleteRead)
                and isinstance(cause.partial, bytes)
                and len(body) + len(cause.partial) > limit
                and response.headers.get("Content-Encoding", "identity").strip().lower()
                == "identity"
            ):
                raise ProtocolError(f"response exceeds {limit} bytes") from exc
            raise
        return bytes(body)
    reply = response.read(limit + 1)
    if len(reply) > limit:
        raise ProtocolError(f"response exceeds {limit} bytes")
    return reply


def _object(reply: bytes) -> dict[str, object]:
    try:
        data = json.loads(reply.decode("utf-8"))
    except (ValueError, RecursionError) as exc:
        raise ProtocolError("invalid JSON response") from exc
    if not isinstance(data, dict):
        raise ProtocolError("expected a JSON object")
    return data
