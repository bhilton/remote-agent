"""Run one local workload and reconcile its events, artifact and process exit."""

import argparse
import hashlib
import json
import re
import subprocess
import sys
from collections.abc import Callable, Iterable, Iterator
from dataclasses import asdict, dataclass
from pathlib import Path
from typing import Literal, Never

CHUNK = 1024 * 1024
LINE_LIMIT = 16 * 1024


def _parse(raw: bytes | bytearray) -> object:
    # Python accepts non-JSON constants and silently keeps the last duplicate.
    def reject(value: str) -> Never:
        raise ValueError(f"invalid JSON constant: {value}")

    def unique(fields: list[tuple[str, object]]) -> dict[str, object]:
        result = dict(fields)
        if len(result) != len(fields):
            raise ValueError("duplicate JSON field")
        return result

    return json.loads(raw.decode(), parse_constant=reject, object_pairs_hook=unique)


@dataclass(frozen=True)
class Workload:
    """Expected identity, file size and per-operation deadline."""

    attempt_id: str
    bytes_to_write: int
    operation_timeout_seconds: int

    @classmethod
    def load(cls, path: Path) -> Workload:
        """Validate the description independently of the executor."""
        return cls.load_with_bytes(path)[0]

    @classmethod
    def load_with_bytes(cls, path: Path) -> tuple[Workload, bytes]:
        """Return the workload and the exact validated bytes for upload."""
        with path.open("rb") as source:
            raw = source.read(CHUNK + 1)
        if len(raw) <= CHUNK:
            match _parse(raw):
                case {
                    "attempt_id": str(name),
                    "bytes_to_write": size,
                    "operation_timeout_seconds": timeout,
                    **extra,
                } if (
                    not extra
                    and re.fullmatch("[a-zA-Z0-9_-]{1,64}", name)
                    and type(size) is int
                    and 1 <= size <= 8 * CHUNK
                    and type(timeout) is int
                    and 1 <= timeout <= 300
                ):
                    return cls(name, size, timeout), raw
        raise ValueError("invalid workload description")


@dataclass(frozen=True)
class Started:
    """An operation began."""

    operation: str


@dataclass(frozen=True)
class Progress:
    """Cumulative bytes written and expected."""

    completed: int
    total: int


@dataclass(frozen=True)
class Measurement:
    """Size and SHA-256 reported on readback."""

    size: int
    digest: str


@dataclass(frozen=True)
class Artifact:
    """The executor reported the fixed data file."""


@dataclass(frozen=True)
class Finished:
    """An operation ended."""

    operation: str
    status: str


@dataclass(frozen=True)
class Terminal:
    """Final outcome of the workload."""

    status: str


type Event = Started | Progress | Measurement | Artifact | Finished | Terminal


def _event(kind: str, payload: object) -> Event:
    match kind, payload:
        case "operation_started", {"operation": str(op)}:
            return Started(op)
        case "progress", {
            "operation": "write",
            "completed_bytes": done,
            "total_bytes": total,
        } if type(done) is int and type(total) is int:
            return Progress(done, total)
        case "measurement", {"bytes": size, "sha256": str(digest)} if type(
            size
        ) is int and re.fullmatch("[0-9a-f]{64}", digest):
            return Measurement(size, digest)
        case "artifact", {"name": "data.bin"}:
            return Artifact()
        case "operation_finished", {"operation": str(op), "status": str(status)}:
            return Finished(op, status)
        case "workload_finished", {"status": str(status)}:
            return Terminal(status)
    raise ValueError("invalid event type or payload")


type Phase = Literal["live", "final"]


@dataclass(frozen=True)
class WorkloadEvent:
    """A validated record and the collection phase that supplied its LF."""

    attempt_id: str
    sequence: int
    payload: Event
    phase: Phase


class _Records:
    def __init__(self, attempt_id: str) -> None:
        self.attempt_id = attempt_id
        self.line = bytearray()
        self.sequence = 0
        self.total = 0

    def feed(self, data: bytes) -> Iterator[Event]:
        """Frame bytes across reads and check each envelope before delivery."""
        for byte in data:
            self.total += 1
            if self.total > CHUNK or len(self.line) >= LINE_LIMIT:
                raise ValueError("event size limit exceeded")
            self.line.append(byte)
            if byte != 10:
                continue
            self.sequence += 1
            record = _parse(self.line)
            self.line.clear()
            match record:
                case {
                    "version": version,
                    "attempt_id": name,
                    "sequence": number,
                    "type": str(kind),
                    "payload": payload,
                } if (
                    type(version) is int
                    and version == 1
                    and name == self.attempt_id
                    and type(number) is int
                    and number == self.sequence
                ):
                    yield _event(kind, payload)
                case _:
                    raise ValueError("invalid event envelope")

    def finish(self) -> None:
        """An EOF mid-record cannot establish complete evidence."""
        if self.line:
            raise ValueError("partial event at end of file")


def decode(chunks: Iterable[bytes], attempt_id: str) -> Iterator[Event]:
    """Deliver complete lines in sequence, retaining partial UTF-8 across reads."""
    records = _Records(attempt_id)
    for chunk in chunks:
        yield from records.feed(chunk)
    records.finish()


class EventDecoder:
    """Check one attempt's lifecycle across live reads and the final drain."""

    def __init__(self, work: Workload) -> None:
        self._records = _Records(work.attempt_id)
        self._size = work.bytes_to_write
        self._previous: Event | None = None

    def feed(self, data: bytes, phase: Phase) -> Iterator[WorkloadEvent]:
        """Yield each valid record before examining any later bytes."""
        records = self._records
        for event in self._ordered(data):
            if isinstance(event, Measurement) and event.size != self._size:
                raise ValueError("unexpected measurement size")
            yield WorkloadEvent(records.attempt_id, records.sequence, event, phase)

    def _ordered(self, data: bytes) -> Iterator[Event]:
        # Local evaluation compares the reported count with the verified file.
        # Rejecting it here would hide independently detectable corruption.
        for event in self._records.feed(data):
            self._validate(event)
            self._previous = event
            yield event

    def _validate(self, event: Event) -> None:
        previous = self._previous
        match previous, event:
            case None, Started("write"):
                return
            case ((Started("write") | Progress()), Progress()):
                done = previous.completed if isinstance(previous, Progress) else 0
                if done < self._size and event == Progress(
                    min(done + CHUNK, self._size), self._size
                ):
                    return
            # The final write or close can still fail after the last progress update.
            case (
                (Started("write") | Progress()),
                Finished("write", "failed" | "timed_out"),
            ):
                return
            case Progress(done, _), Finished("write", "passed") if done == self._size:
                return
            case Finished("write", "passed"), Started("verify"):
                return
            case Started("verify"), Finished("verify", "failed" | "timed_out"):
                return
            case Started("verify"), Measurement():
                return
            case Measurement(), Artifact():
                return
            case Artifact(), Finished("verify", "passed"):
                return
            case Finished(op, status), Terminal(reported) if status == reported and (
                op == "verify" or status != "passed"
            ):
                return
        raise ValueError("invalid workload event order or payload")

    def finish(self) -> None:
        """Require a complete line and a terminal outcome at EOF."""
        self._records.finish()
        if not isinstance(self._previous, Terminal):
            raise ValueError("missing terminal event")


@dataclass(frozen=True)
class Result:
    """Keep an observed failure even when evidence is incomplete."""

    exit_code: int | None
    workload_verdict: Literal["passed", "failed", "indeterminate"]
    evidence_complete: bool


def _artifact(
    output: Path, size: int, download: Callable[[], bool] | None
) -> Measurement | None:
    if download is not None and not download():
        return None
    with (output / "artifacts/data.bin").open("rb") as source:
        data = source.read(size + 1)
    expected = bytes(range(256)) * (size // 256) + bytes(range(size % 256))
    if data != expected:
        return None
    return Measurement(size, hashlib.sha256(data).hexdigest())


def evaluate(
    work: Workload,
    output: Path,
    exit_code: int | None,
    *,
    events_complete: bool = True,
    download: Callable[[], bool] | None = None,
) -> Result:
    """Require consistent events, exit and verified file for success.

    If supplied, download saves the artifact, returns False on confirmed
    size mismatch and raises OSError when transfer is incomplete.
    """
    incomplete = Result(exit_code, "indeterminate", False)
    # Exit 2 includes failure to create the directory. It may belong to another run.
    if exit_code == 2:
        return incomplete
    decoder = EventDecoder(work)
    measurement = None
    try:
        with (output / "events.jsonl").open("rb") as stream:
            while chunk := stream.read(LINE_LIMIT):
                for event in decoder._ordered(chunk):
                    # Check before reading on. A damaged tail cannot erase a failure.
                    match event:
                        case Measurement():
                            measurement = event
                        case Finished("verify", "passed"):
                            actual = _artifact(output, work.bytes_to_write, download)
                            if actual is None:
                                return Result(exit_code, "failed", False)
                            if actual != measurement:
                                return incomplete
                        case Finished(_, "failed" | "timed_out"):
                            incomplete = Result(exit_code, "failed", False)
        decoder.finish()
    except OSError, ValueError, RecursionError:
        return incomplete
    if incomplete.workload_verdict == "failed":
        return Result(exit_code, "failed", events_complete and exit_code == 1)
    if events_complete and exit_code == 0:
        return Result(exit_code, "passed", True)
    return incomplete


def run(executor: Path, workload: Path, output: Path) -> Result:
    """Launch the executor once, reserving stdout for the framework summary."""
    if output.exists(follow_symlinks=False):
        raise FileExistsError(f"output already exists: {output}")
    work = Workload.load(workload)
    process = subprocess.run(
        [executor.absolute(), "--workload", workload, "--output-dir", output],
        stdout=sys.stderr,
        check=False,
    )
    return evaluate(work, output, process.returncode)


def main() -> int:
    """Print a JSON result for a launched attempt and succeed only on a pass."""
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--executor", type=Path, required=True)
    parser.add_argument("--workload", type=Path, required=True)
    parser.add_argument("--output-dir", type=Path, required=True)
    args = parser.parse_args()
    try:
        result = run(args.executor, args.workload, args.output_dir)
    except (OSError, ValueError, RecursionError) as exc:
        parser.error(str(exc))
    print(json.dumps(asdict(result)))
    return 0 if result.workload_verdict == "passed" else 1


if __name__ == "__main__":
    sys.exit(main())
