"""Record current log ends and collect complete groups of application log events."""

from collections.abc import Buffer, Sequence
from dataclasses import dataclass
from urllib.parse import quote

from ._fields import _integer, _text
from ._frames import FrameReader, payload_length
from ._live import _FrameStream, _validate_heartbeat
from ._read import _MAX_OFFSET
from ._transport import Transport
from .errors import ConfigurationError, ProtocolError, RemoteAgentError
from .files import _path, _valid_path

_MEDIA = "application/vnd.remote-agent.follow"
_MAX_HEADERS = 16 << 20
_MAX_FRAMES = 65536
_MAX_FILES = 65536
_MAX_PATH_BYTES = 16 << 20

# Future fields are additive, but a known field in the wrong frame can
# contradict the position a caller will save.
_FIELDS = {
    "cursor": {"cursor"},
    "found": {"file", "path", "offset"},
    "data": {"file", "offset", "len"},
    "renamed": {"file", "path"},
    "rotated": {"file", "offset"},
    "removed": {"file", "offset"},
    "truncated": {"file"},
    "lost": {"path", "offset"},
    "error": {"message", "file", "path"},
}
_KNOWN_FIELDS: set[str] = set().union(*_FIELDS.values())


@dataclass(frozen=True, slots=True)
class LogFound:
    """A file number and its starting position in this response."""

    file: int
    path: str
    offset: int


@dataclass(frozen=True, slots=True)
class LogData:
    """Raw bytes and the most recently announced name of their file."""

    file: int
    offset: int
    data: bytes
    path: str


@dataclass(frozen=True, slots=True)
class LogRenamed:
    """A new matching name for the same file."""

    file: int
    path: str


@dataclass(frozen=True, slots=True)
class LogRotated:
    """The old file was drained after replacement."""

    file: int
    offset: int


@dataclass(frozen=True, slots=True)
class LogRemoved:
    """The file was drained after removal."""

    file: int
    offset: int


@dataclass(frozen=True, slots=True)
class LogTruncated:
    """Delivery restarts at zero after a detected rewrite."""

    file: int


@dataclass(frozen=True, slots=True)
class LogLost:
    """An earlier cursor position could not be recovered."""

    path: str
    offset: int


@dataclass(frozen=True, slots=True)
class LogError:
    """A discovery, file limit or read failure reported by the agent."""

    message: str
    path: str | None = None
    file: int | None = None


type LogEvent = (
    LogFound
    | LogData
    | LogRenamed
    | LogRotated
    | LogRemoved
    | LogTruncated
    | LogLost
    | LogError
)


@dataclass(frozen=True, slots=True)
class LogBatch:
    """One complete group and the position immediately after it."""

    events: tuple[LogEvent, ...]
    cursor: str


@dataclass(frozen=True, slots=True)
class LogBaseline:
    """Individual file ends observed before starting work."""

    cursor: str
    files: tuple[LogFound, ...]


class IncompleteBaselineError(RemoteAgentError):
    """Some log positions could not be established."""

    def __init__(self, errors: tuple[LogError, ...]) -> None:
        super().__init__(errors)
        self.errors = errors

    def __str__(self) -> str:
        return f"incomplete log baseline ({len(self.errors)} errors)"


@dataclass(slots=True)
class _Position:
    path: str
    offset: int


def _string(header: dict[str, object], name: str) -> str:
    value = _text(header, name)
    try:
        value.encode()
    except UnicodeEncodeError as exc:
        raise ProtocolError(f"invalid {name}") from exc
    return value


class LogStream(_FrameStream[LogBatch]):
    """Read complete batches. Only finite requests can end normally."""

    def __init__(
        self,
        transport: Transport,
        paths: Sequence[str],
        read_timeout: float | None,
        *,
        baseline: bool = False,
        cursor: str | None = None,
        heartbeat: int | None = None,
    ) -> None:
        path = _request(paths, baseline, cursor, heartbeat)
        self._continuous = heartbeat is not None
        self._baseline = baseline
        self._from_start = not baseline and cursor is None
        self._complete = False
        self._frames = self._bytes = self._header_bytes = self._path_bytes = 0
        self._seen: set[int] = set()
        self._files: dict[int, _Position] = {}
        self._failed: set[int] = set()
        super().__init__(transport, path, _MEDIA, heartbeat, read_timeout)

    def _next_event(self, reader: FrameReader) -> LogBatch:
        events: list[LogEvent] = []
        if not self._baseline:
            self._frames = self._bytes = self._header_bytes = 0
        while True:
            self._check_cancelled()
            try:
                header = reader.header()
            except StopIteration:
                if self._continuous:
                    raise ProtocolError("continuous log response ended") from None
                if not self._complete:
                    raise ProtocolError("missing final log cursor") from None
                raise
            # Even a skipped frame starts another group.
            self._complete = False
            self._frames += 1
            self._header_bytes += reader.header_bytes
            if self._frames > _MAX_FRAMES or self._header_bytes > _MAX_HEADERS:
                raise ProtocolError("log group exceeds frame or header limit")
            kind = _string(header, "event")
            length = payload_length(header)
            self._bytes += length
            if self._bytes >= (1 << 20) + 65536:
                raise ProtocolError("log payload limit exceeded")
            if kind not in _FIELDS:
                reader.payload(length)
                continue
            if (header.keys() & _KNOWN_FIELDS) - _FIELDS[kind]:
                raise ProtocolError(f"unexpected field in {kind} frame")
            if kind == "cursor":
                self._complete = True
                return LogBatch(tuple(events), _string(header, "cursor"))
            if self._baseline and kind not in ("found", "error"):
                raise ProtocolError("unexpected baseline event")
            events.append(self._decode(kind, header, reader, length))

    def _decode(
        self, kind: str, header: dict[str, object], reader: FrameReader, length: int
    ) -> LogEvent:
        if kind == "lost":
            return LogLost(_path(header), _integer(header, "offset"))
        if kind == "error" and "file" not in header:
            return LogError(
                _string(header, "message"), _path(header) if "path" in header else None
            )
        number = _integer(header, "file", 1)
        if kind == "found":
            if number in self._seen or len(self._seen) >= _MAX_FILES:
                raise ProtocolError("duplicate or excessive log file numbers")
            self._seen.add(number)
            pos = _Position(_path(header), _integer(header, "offset"))
            # Without a cursor, accepting a later offset silently skips history.
            if self._from_start and pos.offset:
                raise ProtocolError("expected log delivery from zero")
            self._files[number] = pos
        elif number not in self._files:
            raise ProtocolError("unknown or retired log file")
        else:
            pos = self._files[number]
        # A failed read may silently retire a draining file. Keep its position
        # for recovery without charging it against the active file limit.
        if kind == "error":
            if _path(header) != pos.path:
                raise ProtocolError("unexpected read error path")
            self._failed.add(number)
            return LogError(_string(header, "message"), pos.path, number)
        # Even data can accompany a repeated, suppressed read error. Count
        # this file for its event, but it can still retire silently afterwards.
        active = len(self._files) - len(self._failed) + int(number in self._failed)
        if active > 256:
            raise ProtocolError("too many active log files")
        if kind in ("found", "renamed"):
            if kind == "renamed":
                self._path_bytes -= len(pos.path.encode())
                pos.path = _path(header)
            self._path_bytes += len(pos.path.encode())
            if self._path_bytes > _MAX_PATH_BYTES:
                raise ProtocolError("retained log paths exceed limit")
            if kind == "found":
                return LogFound(number, pos.path, pos.offset)
            return LogRenamed(number, pos.path)
        if kind == "truncated":
            pos.offset = 0
            return LogTruncated(number)
        offset = _integer(header, "offset")
        if offset != pos.offset or offset + length > _MAX_OFFSET:
            raise ProtocolError("invalid log offset")
        if kind == "data":
            pos.offset += length
            return LogData(number, offset, reader.payload(length), pos.path)
        del self._files[number]
        self._failed.discard(number)
        self._path_bytes -= len(pos.path.encode())
        if kind == "removed":
            return LogRemoved(number, offset)
        return LogRotated(number, offset)


def _request(
    paths: Sequence[str], baseline: bool, cursor: str | None, heartbeat: int | None
) -> str:
    if (
        not isinstance(paths, Sequence)
        or isinstance(paths, (str, Buffer))
        or not 1 <= len(paths) <= 64
    ):
        raise ConfigurationError("expected a sequence of 1 to 64 log paths")
    query = []
    for path in paths:
        if not _valid_path(path):
            raise ConfigurationError("invalid log path")
        query.append("path=" + quote(path, safe=""))
    query.append("once=true" if heartbeat is None else f"heartbeat_seconds={heartbeat}")
    if baseline:
        query.append("start=end")
    if cursor is not None:
        if not isinstance(cursor, str) or not cursor:
            raise ConfigurationError("expected a nonempty log cursor")
        try:
            query.append("cursor=" + quote(cursor, safe=""))
        except UnicodeEncodeError as exc:
            raise ConfigurationError("invalid log cursor") from exc
    return "/v1/follow?" + "&".join(query)


class Logs:
    """Collect log evidence through the owning client's HTTPS connection pool."""

    def __init__(self, transport: Transport) -> None:
        self._transport = transport

    def collect(
        self,
        paths: Sequence[str],
        *,
        cursor: str | None = None,
        read_timeout: float | None = None,
    ) -> LogStream:
        """Drain matches from the start or resume after a retained batch."""
        return LogStream(self._transport, paths, read_timeout, cursor=cursor)

    def follow(
        self,
        paths: Sequence[str],
        *,
        cursor: str | None = None,
        heartbeat_seconds: int = 5,
        read_timeout: float | None = None,
    ) -> LogStream:
        """Observe matches continuously, yielding a batch even for quiet cursors."""
        _validate_heartbeat(heartbeat_seconds)
        return LogStream(
            self._transport,
            paths,
            read_timeout,
            cursor=cursor,
            heartbeat=heartbeat_seconds,
        )

    def baseline(
        self, paths: Sequence[str], *, read_timeout: float | None = None
    ) -> LogBaseline:
        """Record current ends or raise IncompleteBaselineError on reported errors."""
        files: list[LogFound] = []
        errors: list[LogError] = []
        with LogStream(self._transport, paths, read_timeout, baseline=True) as stream:
            for batch in stream:
                for event in batch.events:
                    if isinstance(event, LogFound):
                        files.append(event)
                    elif isinstance(event, LogError):
                        errors.append(event)
        if errors:
            raise IncompleteBaselineError(tuple(errors))
        return LogBaseline(batch.cursor, tuple(files))
