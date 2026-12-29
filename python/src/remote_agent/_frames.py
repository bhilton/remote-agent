"""Read bounded JSON lines and their adjacent binary payloads."""

import json
from collections.abc import Iterator
from typing import Never

from ._fields import _integer, _text
from .errors import ProtocolError

_MAX_LINE = 4 << 20


def _invalid_constant(value: str) -> Never:
    raise ProtocolError("invalid JSON number in frame")


def _header(line: bytearray) -> dict[str, object]:
    try:
        fields = json.loads(line.decode("utf-8"), parse_constant=_invalid_constant)
    except (ValueError, RecursionError) as exc:
        raise ProtocolError("invalid frame header") from exc
    if not isinstance(fields, dict):
        raise ProtocolError("expected a frame object")
    _text(fields, "event")
    if "offset" in fields:
        _integer(fields, "offset")
    return fields


def payload_length(header: dict[str, object]) -> int:
    """Validate lengths even on frames the caller will skip."""
    if "len" not in header and header["event"] != "data":
        return 0
    length = _integer(header, "len", 1)
    if length > 65536:
        raise ProtocolError("invalid frame payload length")
    return length


class FrameReader:
    """Read headers separately so invalid events fail before awaiting more bytes."""

    def __init__(self, chunks: Iterator[bytes]) -> None:
        self.header_bytes = 0
        self._chunks = chunks
        self._chunk = b""
        self._pos = 0

    def _available(self) -> bool:
        if self._pos == len(self._chunk):
            self._chunk = next(self._chunks, b"")
            self._pos = 0
        return bool(self._chunk)

    def header(self) -> dict[str, object]:
        """Scan each byte only once even when a line spans many tiny chunks."""
        line = bytearray()
        while self._available():
            end = self._chunk.find(b"\n", self._pos)
            stop = len(self._chunk) if end < 0 else end + 1
            if len(line) + stop - self._pos > _MAX_LINE:
                raise ProtocolError("frame header too long")
            line.extend(self._chunk[self._pos : stop])
            self._pos = stop
            if end >= 0:
                self.header_bytes = len(line)
                return _header(line)
        if line:
            raise ProtocolError("incomplete frame header")
        raise StopIteration

    def payload(self, length: int) -> bytes:
        """Read exactly the validated byte count, preserving the following header."""
        data = bytearray()
        while len(data) < length:
            if not self._available():
                raise ProtocolError("incomplete frame payload")
            stop = min(len(self._chunk), self._pos + length - len(data))
            data.extend(self._chunk[self._pos : stop])
            self._pos = stop
        return bytes(data)
