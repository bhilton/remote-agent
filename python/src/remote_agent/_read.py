"""Finite reads of files and captured process output."""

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

_MAX_OFFSET = (1 << 63) - 1


def _length(response: BaseHTTPResponse, offset: int) -> int:
    headers = response.headers
    # Splitting a joined value at the first parameter can hide a second type.
    content_type = headers.get("Content-Type", "")
    media = content_type.partition(";")[0]
    encoding = headers.get("Content-Encoding", "identity")
    if (
        "," in content_type
        or media.strip().lower() != "application/octet-stream"
        or encoding.strip().lower() != "identity"
        or "Transfer-Encoding" in headers
        # An HTTP range would give a second origin for the delivered bytes.
        or "Content-Range" in headers
    ):
        raise ProtocolError("expected raw binary response without a range")

    # urllib3 joins repeated values with commas, including equal lengths.
    value = headers.get("Content-Length", "")
    if not value.isascii() or not value.isdecimal():
        raise ProtocolError("invalid content length")
    try:
        length = int(value)
    except ValueError as exc:
        # Python limits the number of digits in an integer conversion.
        raise ProtocolError("invalid content length") from exc
    if offset + length > _MAX_OFFSET:
        raise ProtocolError("end offset exceeds int64")
    return length


class ReadStream(Iterator[bytes]):
    """Read binary chunks of up to 64 KiB. Use one reader and close on early exit.

    Resume from the bytes saved. Keep the greatest observed end separately
    so a shorter retry cannot hide missing bytes after a disconnect.
    """

    def __init__(self, transport: Transport, path: str, offset: int) -> None:
        if type(offset) is not int or not 0 <= offset <= _MAX_OFFSET:
            raise ConfigurationError("offset must be a nonnegative int64")
        separator = "&" if "?" in path else "?"
        self._response: BaseHTTPResponse | None = transport.open_binary(
            f"{path}{separator}offset={offset}"
        )
        try:
            self._remaining = _length(self._response, offset)
            self._end_offset = offset + self._remaining
        except BaseException:
            self._close_after_error()
            raise

    @property
    def end_offset(self) -> int:
        """Advertised absolute end of this response, even if reading fails."""
        return self._end_offset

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

    def __next__(self) -> bytes:
        if self._response is None:
            raise StopIteration
        try:
            # read1 delivers buffered bytes before another socket read can fail.
            # Even an empty response needs a positive read to release the socket.
            with transport_errors():
                chunk = self._response.read1(65536, decode_content=False)
            if len(chunk) > self._remaining:
                raise ProtocolError("response exceeds declared length")
            if not chunk and self._remaining:
                raise TransientTransportError("incomplete binary response")
            self._remaining -= len(chunk)
            if not self._remaining:
                self.close()
        except BaseException:
            self._close_after_error()
            raise
        if not chunk:
            raise StopIteration
        return chunk
