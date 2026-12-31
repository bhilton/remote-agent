"""Stream files, captured process output and directory archives."""

from collections.abc import Iterator
from contextlib import suppress
from types import TracebackType
from typing import Self

from urllib3.response import BaseHTTPResponse

from ._transport import Transport, transport_errors
from .errors import (
    ConfigurationError,
    ProtocolError,
    RemoteAgentError,
    TransientTransportError,
)

_CHUNK_SIZE = 64 * 1024
_MAX_OFFSET = (1 << 63) - 1


def _validate_binary(response: BaseHTTPResponse, media_type: str) -> None:
    headers = response.headers
    # Splitting a joined value at the first parameter can hide a second type.
    content_type = headers.get("Content-Type", "")
    media = content_type.partition(";")[0]
    encoding = headers.get("Content-Encoding", "identity")
    if (
        "," in content_type
        or media.strip().lower() != media_type
        or encoding.strip().lower() != "identity"
        # An HTTP range would give a second origin for the delivered bytes.
        or "Content-Range" in headers
    ):
        raise ProtocolError("expected raw binary response without a range")


def _length(response: BaseHTTPResponse) -> int:
    # Parsers may leave HTTP padding intact. Only space and tab are allowed.
    # urllib3 joins repeated values with commas, including equal lengths.
    value = response.headers.get("Content-Length", "").strip(" \t")
    if not value.isascii() or not value.isdecimal():
        raise ProtocolError("invalid content length")
    try:
        length = int(value)
    except ValueError as exc:
        # Python limits the number of digits in an integer conversion.
        raise ProtocolError("invalid content length") from exc
    return length


class _BinaryStream(Iterator[bytes]):
    def __init__(
        self,
        transport: Transport,
        path: str,
        media_type: str,
        *,
        allow_chunked: bool = False,
    ) -> None:
        self._chunks: Iterator[bytes] | None = None
        self._response: BaseHTTPResponse | None = transport.open_binary(path)
        try:
            _validate_binary(self._response, media_type)
            headers = self._response.headers
            if "Transfer-Encoding" in headers:
                if (
                    not allow_chunked
                    or headers["Transfer-Encoding"].strip().lower() != "chunked"
                    or "Content-Length" in headers
                ):
                    raise ProtocolError("invalid binary transfer encoding")
                # read1 can report a malformed chunk length as a disconnect.
                self._chunks = self._response.read_chunked(
                    _CHUNK_SIZE, decode_content=False
                )
            else:
                self._remaining = _length(self._response)
        except BaseException:
            self._close_after_error()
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
            self._close_after_error()

    def _close_after_error(self) -> None:
        # A socket close failure must not replace the original error or cancellation.
        with suppress(RemoteAgentError):
            self.close()

    def close(self) -> None:
        """Discard unread bytes and close the response. Safe to repeat."""
        if self._response is not None:
            response, self._response = self._response, None
            with transport_errors():
                response.close()
                self._chunks = None

    def __next__(self) -> bytes:
        if self._response is None:
            raise StopIteration
        try:
            with transport_errors():
                if self._chunks is not None:
                    chunk = next(self._chunks, b"")
                    done = not chunk
                else:
                    # read1 delivers buffered bytes before another socket read
                    # can fail. Even an empty body needs a positive read.
                    chunk = self._response.read1(_CHUNK_SIZE, decode_content=False)
                    if len(chunk) > self._remaining:
                        raise ProtocolError("response exceeds declared length")
                    if not chunk and self._remaining:
                        raise TransientTransportError("incomplete binary response")
                    self._remaining -= len(chunk)
                    done = self._remaining == 0
            if done:
                self.close()
        except BaseException:
            self._close_after_error()
            raise
        if not chunk:
            raise StopIteration
        return chunk


class ArchiveStream(_BinaryStream):
    """Read raw tar bytes in chunks of up to 64 KiB with one reader.

    Iterate through HTTP completion even after tar end markers. Close on
    early exit and restart interrupted transfers from the beginning.
    """

    def __init__(self, transport: Transport, path: str) -> None:
        super().__init__(transport, path, "application/x-tar", allow_chunked=True)


class ReadStream(_BinaryStream):
    """Read binary chunks of up to 64 KiB. Use one reader and close on early exit.

    Resume from the bytes saved. Keep the greatest observed end separately
    so a shorter retry cannot hide missing bytes after a disconnect.
    """

    def __init__(self, transport: Transport, path: str, offset: int) -> None:
        if type(offset) is not int or not 0 <= offset <= _MAX_OFFSET:
            raise ConfigurationError("offset must be a nonnegative int64")
        separator = "&" if "?" in path else "?"
        super().__init__(
            transport, f"{path}{separator}offset={offset}", "application/octet-stream"
        )
        self._end_offset = offset + self._remaining
        if self._end_offset > _MAX_OFFSET:
            self._close_after_error()
            raise ProtocolError("end offset exceeds int64")

    @property
    def end_offset(self) -> int:
        """Advertised absolute end of this response, even if reading fails."""
        return self._end_offset
