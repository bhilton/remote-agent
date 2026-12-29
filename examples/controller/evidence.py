"""Store live evidence before advancing the corresponding resume position."""

import json
from pathlib import Path

from remote_agent import (
    LogBatch,
    LogData,
    LogError,
    LogEvent,
    LogFound,
    LogLost,
    LogRemoved,
    LogRenamed,
    LogRotated,
    LogTruncated,
)


def append(path: Path, data: bytes) -> None:
    """Require a full write and successful close before reporting progress."""
    with path.open("ab") as file:
        if file.write(data) != len(data):
            raise OSError("short local write")


class Logs:
    """Map response-local file numbers to segments in the results directory."""

    def __init__(self, directory: Path):
        self.directory = directory
        self.cursor: str | None = None
        self.complete = True
        self._response = 0
        self._count = 0
        self._files: dict[int, str] = {}

    def begin(self) -> None:
        """Forget file numbers, even on a successful resume."""
        self._response += 1
        self._files.clear()

    def _record(self, event: str, **fields: object) -> None:
        record = {"event": event, "response": self._response}
        record.update(
            {key: value for key, value in fields.items() if value is not None}
        )
        append(self.directory / "events.jsonl", json.dumps(record).encode() + b"\n")

    def commit(self, batch: LogBatch) -> None:
        """Retain a complete group and remember its cursor for the next request."""
        for event in batch.events:
            self._apply(event)
        self.cursor = batch.cursor

    def _apply(self, event: LogEvent) -> None:
        if isinstance(event, LogData):
            if event.file not in self._files:
                self._count += 1
                name = f"{self._count:06}"
                self._record(
                    "segment",
                    name=name,
                    file=event.file,
                    path=event.path,
                    offset=event.offset,
                )
                self._files[event.file] = name
            append(self.directory / self._files[event.file], event.data)
            return

        if isinstance(event, (LogTruncated, LogRemoved, LogRotated)):
            self._files.pop(event.file, None)
        if isinstance(event, (LogTruncated, LogLost, LogError)):
            self.complete = False

        if isinstance(event, LogFound):
            self._record("found", file=event.file, path=event.path, offset=event.offset)
        elif isinstance(event, LogRenamed):
            self._record("renamed", file=event.file, path=event.path)
        elif isinstance(event, LogRotated):
            self._record("rotated", file=event.file, offset=event.offset)
        elif isinstance(event, LogRemoved):
            self._record("removed", file=event.file, offset=event.offset)
        elif isinstance(event, LogTruncated):
            self._record("truncated", file=event.file)
        elif isinstance(event, LogLost):
            self._record("lost", path=event.path, offset=event.offset)
        elif isinstance(event, LogError):
            self._record(
                "error", file=event.file, path=event.path, message=event.message
            )
