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


def decode(chunks: Iterable[bytes], attempt_id: str) -> Iterator[Event]:
    """Deliver complete lines in sequence, retaining partial UTF-8 across reads."""
    line = bytearray()
    sequence = 1
    total = 0
    for chunk in chunks:
        for byte in chunk:
            total += 1
            if total > CHUNK or len(line) >= LINE_LIMIT:
                raise ValueError("event size limit exceeded")
            line.append(byte)
            if byte != 10:
                continue
            match _parse(line):
                case {
                    "version": version,
                    "attempt_id": name,
                    "sequence": number,
                    "type": str(kind),
                    "payload": payload,
                } if (
                    type(version) is int
                    and version == 1
                    and name == attempt_id
                    and type(number) is int
                    and number == sequence
                ):
                    yield _event(kind, payload)
                case _:
                    raise ValueError("invalid event envelope")
            line.clear()
            sequence += 1
    if line:
        raise ValueError("partial event at end of file")


@dataclass(frozen=True)
class Result:
    """Keep an observed failure even when evidence is incomplete."""

    exit_code: int | None
    workload_verdict: Literal["passed", "failed", "indeterminate"]
    evidence_complete: bool


def _operations(events: Iterator[Event], size: int) -> Finished | Measurement:
    if next(events) != Started("write"):
        raise ValueError("expected write start")
    done = 0
    event = next(events)
    while isinstance(event, Progress):
        if done == size or event != Progress(min(done + CHUNK, size), size):
            raise ValueError("invalid progress")
        done = event.completed
        event = next(events)
    # The final write or close can still fail after the last progress update.
    match event:
        case Finished("write", "failed" | "timed_out"):
            return event
    if done != size or event != Finished("write", "passed"):
        raise ValueError("incomplete write")

    if next(events) != Started("verify"):
        raise ValueError("expected verify start")
    event = next(events)
    match event:
        case Finished("verify", "failed" | "timed_out"):
            return event
    if not isinstance(event, Measurement) or next(events) != Artifact():
        raise ValueError("missing verification evidence")
    if next(events) != Finished("verify", "passed"):
        raise ValueError("incomplete verification")
    return event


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
    try:
        with (output / "events.jsonl").open("rb") as stream:
            events = decode(iter(lambda: stream.read(LINE_LIMIT), b""), work.attempt_id)
            outcome = _operations(events, work.bytes_to_write)
            if isinstance(outcome, Finished):
                incomplete = Result(exit_code, "failed", False)
                terminal = next(events) == Terminal(outcome.status)
                complete = (
                    events_complete
                    and terminal
                    and next(events, None) is None
                    and exit_code == 1
                )
                return Result(exit_code, "failed", complete)

            # A damaged terminal record cannot erase conclusive artifact corruption.
            size = work.bytes_to_write
            if download is not None and not download():
                return Result(exit_code, "failed", False)
            with (output / "artifacts/data.bin").open("rb") as source:
                data = source.read(size + 1)
            expected = bytes(range(256)) * (size // 256) + bytes(range(size % 256))
            if data != expected:
                return Result(exit_code, "failed", False)
            if (
                events_complete
                and next(events) == Terminal("passed")
                and next(events, None) is None
                and exit_code == 0
                and outcome == Measurement(size, hashlib.sha256(data).hexdigest())
            ):
                return Result(exit_code, "passed", True)
    except OSError, ValueError, StopIteration, RecursionError:
        return incomplete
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
