"""Decode complete live frames and retain cursor-confirmed application logs."""

import json
from collections.abc import Iterable, Iterator
from dataclasses import dataclass
from pathlib import Path

type Header = dict[str, object]
type Frame = tuple[Header, bytes]


def _number(header: Header, key: str) -> int:
    value = header.get(key)
    if type(value) is not int or not 0 <= value < 2**63:
        raise ValueError(f"invalid {key}")
    return value


def _text(header: Header, key: str) -> str:
    value = header.get(key)
    if not isinstance(value, str) or not value:
        raise ValueError(f"invalid {key}")
    return value


def _frames(chunks: Iterable[bytes], limit: int) -> Iterator[Frame]:
    # HTTP chunks and frame boundaries are independent. In particular there
    # is no separator between a binary payload and the next header.
    source = iter(chunks)
    pending = bytearray()
    while True:
        while (end := pending.find(b"\n")) < 0:
            if len(pending) > 4 << 20:
                raise ValueError("frame header too long")
            chunk = next(source, None)
            if chunk is None:
                if pending:
                    raise ValueError("incomplete frame header")
                return
            pending.extend(chunk)
        if end > 4 << 20:
            raise ValueError("frame header too long")
        header = json.loads(pending[:end].decode("utf-8"))
        del pending[: end + 1]
        if not isinstance(header, dict):
            raise ValueError("expected an event object")
        event = _text(header, "event")
        if "offset" in header:
            _number(header, "offset")
        length = 0
        if "len" in header or event == "data":
            length = _number(header, "len")
            if not 1 <= length <= limit:
                raise ValueError("invalid frame length")
        while len(pending) < length:
            chunk = next(source, None)
            if chunk is None:
                raise ValueError("incomplete frame payload")
            pending.extend(chunk)
        yield header, bytes(memoryview(pending)[:length])
        del pending[:length]


def output(chunks: Iterable[bytes], offset: int) -> Iterator[bytes]:
    """Yield complete output, using empty bytes for heartbeat progress."""
    for header, data in _frames(chunks, 65536):
        if header["event"] == "heartbeat":
            if data or "offset" in header:
                raise ValueError("invalid heartbeat")
            yield b""
        elif header["event"] == "data":
            if _number(header, "offset") != offset or offset + len(data) >= 2**63:
                raise ValueError("invalid output offset")
            offset += len(data)
            yield data


@dataclass
class Batch:
    """A group that can be applied without retaining partial decoder state."""

    frames: list[Frame]
    cursor: str


def batches(chunks: Iterable[bytes], once: bool) -> Iterator[Batch]:
    """Discard partial groups on disconnect and check for a valid final cursor."""
    group: list[Frame] = []
    ended = False
    for header, data in _frames(chunks, 16 << 20):
        ended = header["event"] == "cursor"
        if ended:
            if data:
                raise ValueError("unexpected cursor payload")
            yield Batch(group, _text(header, "cursor"))
            group = []
        elif header["event"] in (
            "found",
            "data",
            "renamed",
            "rotated",
            "truncated",
            "removed",
            "lost",
            "error",
        ):
            group.append((header, data))
    if not once or not ended:
        raise ValueError("unexpected end of log response")


@dataclass
class _Segment:
    path: str
    offset: int
    name: str = ""


class Logs:
    """Map response-local numbers to segments in the results directory."""

    def __init__(self, directory: Path):
        self.directory = directory
        self.cursor = ""
        self.complete = True
        self._resumed = False
        self._response = 0
        self._count = 0
        self._files: dict[int, _Segment] = {}

    def begin(self) -> None:
        """Forget file numbers, even on a successful resume."""
        # Later batches advance the cursor but cannot justify missing
        # initial bytes in a response requested without one.
        self._resumed = bool(self.cursor)
        self._response += 1
        self._files.clear()

    def _record(self, header: Header) -> None:
        with (self.directory / "events.jsonl").open("a", encoding="utf-8") as journal:
            print(json.dumps({**header, "response": self._response}), file=journal)

    def commit(self, batch: Batch) -> None:
        """Retain a complete group and remember its cursor for the next request."""
        for header, data in batch.frames:
            self._apply(header, data)
        self.cursor = batch.cursor

    def _apply(self, header: Header, data: bytes) -> None:
        event = header["event"]
        if data and event != "data":
            raise ValueError("unexpected lifecycle payload")
        if event in ("lost", "found", "renamed") or "path" in header:
            _text(header, "path")
        if event == "lost":
            _number(header, "offset")
        if event == "error":
            _text(header, "message")
        if event not in ("lost", "error") or "file" in header:
            number = _number(header, "file")
            segment = self._files.get(number)
            if not number or (segment is None) != (event == "found"):
                raise ValueError("invalid file number")
            if segment is None:
                offset = _number(header, "offset")
                if offset and not self._resumed:
                    raise ValueError("nonzero log offset without a resume cursor")
                self._files[number] = _Segment(_text(header, "path"), offset)
            elif event == "renamed":
                segment.path = _text(header, "path")
            elif event == "truncated":
                self._files[number] = _Segment(segment.path, 0)
            elif event in ("data", "rotated", "removed"):
                if _number(header, "offset") != segment.offset:
                    raise ValueError("inconsistent log offset")
                if event == "data":
                    self._append(number, segment, data)
                    return
                del self._files[number]
        self._record(header)
        if event in ("truncated", "lost", "error"):
            self.complete = False

    def _append(self, number: int, segment: _Segment, data: bytes) -> None:
        if not segment.name:
            self._count += 1
            segment.name = f"{self._count:06}"
            self._record(
                {
                    "event": "segment",
                    "name": segment.name,
                    "file": number,
                    "path": segment.path,
                    "offset": segment.offset,
                }
            )
        with (self.directory / segment.name).open("ab") as file:
            segment.offset += file.write(data)
