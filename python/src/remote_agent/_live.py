"""Manage cancellable framed streams and decode captured process output."""

from abc import abstractmethod
from collections.abc import Iterator
from contextlib import nullcontext, suppress
from dataclasses import dataclass
from threading import Lock
from types import TracebackType
from typing import Self

from urllib3.response import BaseHTTPResponse

from . import _tls
from ._frames import FrameReader, payload_length
from ._read import _CHUNK_SIZE, _MAX_OFFSET, _length
from ._transport import Transport, transport_errors
from .errors import (
    ConfigurationError,
    ProtocolError,
    RemoteAgentError,
    StreamCancelledError,
    TransientTransportError,
)

_MEDIA = "application/vnd.remote-agent.output"


@dataclass(frozen=True, slots=True)
class OutputData:
    """A complete frame beginning at an absolute byte offset."""

    offset: int
    data: bytes


@dataclass(frozen=True, slots=True)
class OutputHeartbeat:
    """The stream is responsive without any new output."""


def _fixed(response: BaseHTTPResponse, remaining: int) -> Iterator[bytes]:
    while remaining:
        chunk = response.read1(_CHUNK_SIZE, decode_content=False)
        if not chunk:
            raise TransientTransportError("incomplete stream response")
        if len(chunk) > remaining:
            raise ProtocolError("stream exceeds declared length")
        remaining -= len(chunk)
        yield chunk


def _chunks(response: BaseHTTPResponse, media: str) -> Iterator[bytes]:
    headers = response.headers
    if (
        headers.get("Content-Type", "").strip().lower() != media
        or headers.get("Content-Encoding", "identity").strip().lower() != "identity"
        or "Content-Range" in headers
    ):
        raise ProtocolError(f"expected raw {media} without a range")
    if "Transfer-Encoding" in headers:
        if (
            headers["Transfer-Encoding"].strip().lower() != "chunked"
            or "Content-Length" in headers
        ):
            raise ProtocolError("invalid stream transfer encoding")
        return response.read_chunked(_CHUNK_SIZE, decode_content=False)
    return _fixed(response, _length(response))


class _FrameStream[T](Iterator[T]):
    """Own a single reader and coordinate cancellation with its delivery."""

    def __init__(
        self,
        transport: Transport,
        path: str,
        media: str,
        heartbeat: int | None,
        read_timeout: float | None,
    ) -> None:
        self._lock = Lock()
        self._cancelled = False
        self._reader: FrameReader | None = None
        self._response = transport.open_live(path, media, heartbeat, read_timeout)
        try:
            self._reader = FrameReader(_chunks(self._response, media))
        except BaseException:
            with suppress(RemoteAgentError), transport_errors():
                self._response.close()
            raise

    def __enter__(self) -> Self:
        return self

    def __exit__(
        self,
        exc_type: type[BaseException] | None,
        exc_value: BaseException | None,
        traceback: TracebackType | None,
    ) -> None:
        if exc_type is None:
            self.close()
        else:
            with suppress(RemoteAgentError):
                self.close()

    def cancel(self) -> None:
        """Interrupt a pending or future read without stopping the command."""
        with self._lock:
            if self._reader is None or self._cancelled:
                return
            self._cancelled = True
            if _tls.WINDOWS:
                return
            # Closing a buffered reader from here can deadlock on its read lock.
            # Even if the socket has already gone, discard buffered events.
            with suppress(OSError, ValueError, RuntimeError):
                self._response.shutdown()

    def close(self) -> None:
        """Release resources on the reader thread. Safe to repeat."""
        with self._lock:
            if self._reader is None:
                return
            self._reader = None
        with transport_errors():
            self._response.close()

    def _check_cancelled(self) -> None:
        with self._lock:
            if self._cancelled:
                raise StreamCancelledError("stream cancelled")

    def __next__(self) -> T:
        if self._reader is None:
            raise StopIteration
        try:
            self._check_cancelled()
            with (
                _tls.live_check.set(self._check_cancelled)
                if _tls.WINDOWS
                else nullcontext(),
                transport_errors(),
            ):
                event = self._next_event(self._reader)
            self._check_cancelled()
            return event
        except BaseException as exc:
            with suppress(RemoteAgentError):
                self.close()
            # Closing commits the terminal result under the same lock as cancel.
            # Never translate a KeyboardInterrupt into a stream failure.
            if self._cancelled and isinstance(exc, Exception):
                raise StreamCancelledError("stream cancelled") from None
            raise

    @abstractmethod
    def _next_event(self, reader: FrameReader) -> T: ...


def _validate_heartbeat(heartbeat: int) -> None:
    if type(heartbeat) is not int or not 1 <= heartbeat <= 300:
        raise ConfigurationError(
            "heartbeat_seconds must be 1 through 300 whole seconds"
        )


class OutputStream(_FrameStream[OutputData | OutputHeartbeat]):
    """One reader follows complete events. Another thread can call cancel()."""

    def __init__(
        self,
        transport: Transport,
        path: str,
        offset: int,
        heartbeat: int,
        read_timeout: float | None,
    ) -> None:
        if type(offset) is not int or not 0 <= offset <= _MAX_OFFSET:
            raise ConfigurationError("offset must be a nonnegative int64")
        _validate_heartbeat(heartbeat)
        self._offset = offset
        query = f"?follow=true&offset={offset}&heartbeat_seconds={heartbeat}"
        super().__init__(transport, path + query, _MEDIA, heartbeat, read_timeout)

    def _next_event(self, reader: FrameReader) -> OutputData | OutputHeartbeat:
        while True:
            header = reader.header()
            event = header["event"]
            if event == "heartbeat":
                if "len" in header or "offset" in header:
                    raise ProtocolError("unexpected heartbeat length or offset")
                return OutputHeartbeat()
            length = payload_length(header)
            if event != "data":
                reader.payload(length)
                continue
            if (
                header.get("offset") != self._offset
                or self._offset + length > _MAX_OFFSET
            ):
                raise ProtocolError("invalid output offset")
            data = OutputData(self._offset, reader.payload(length))
            self._offset += length
            return data
