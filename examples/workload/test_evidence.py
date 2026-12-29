"""Exercise remote transfer boundaries independently of workload decoding."""

from collections.abc import Iterator
from pathlib import Path, PurePosixPath
from threading import Event
from time import monotonic
from unittest.mock import MagicMock

import pytest

from evidence import collect
from framework import Result, Workload
from observer import Observer
from remote_agent import (
    LogBatch,
    LogData,
    LogError,
    LogEvent,
    LogFound,
    LogRotated,
    TransportError,
)

REMOTE = PurePosixPath("/attempt/output")
PATH = str(REMOTE / "events.jsonl")
WORK = Workload("fixture", 3, 10)
FIXTURES = Path(__file__).parent / "testdata"
SUCCESS = (FIXTURES / "success.jsonl").read_bytes()
TIMEOUT = (FIXTURES / "timeout.jsonl").read_bytes()
DATA = bytes(range(3))


def _client(events: bytes = SUCCESS, data: bytes = DATA) -> MagicMock:
    client = MagicMock()
    logs = client.logs.collect.return_value.__enter__.return_value
    logs.__iter__.return_value = [
        LogBatch((LogFound(1, PATH, 0), LogData(1, 0, events[:9], PATH)), "a"),
        LogBatch((LogData(1, 9, events[9:], PATH),), "b"),
    ]
    file = client.files.read.return_value.__enter__.return_value
    file.end_offset = len(data)
    file.__iter__.return_value = [data]
    return client


def _collect(client: MagicMock, local: Path, code: int | None = 0) -> Result:
    return collect(client, WORK, REMOTE, local, code, timeout_seconds=2)


def test_success(tmp_path: Path) -> None:
    """Start at zero and publish both fixed paths."""
    client = _client()
    assert _collect(client, tmp_path) == Result(0, "passed", True)
    client.logs.collect.assert_called_once_with([PATH], cursor=None)
    client.files.read.assert_called_once_with(str(REMOTE / "artifacts/data.bin"))
    assert (tmp_path / "events.jsonl").read_bytes() == SUCCESS
    assert (tmp_path / "artifacts/data.bin").read_bytes() == DATA


def test_exit(tmp_path: Path) -> None:
    """Never adopt exit 2 output or invent an exit for a lost process."""
    client = _client()
    assert _collect(client, tmp_path, 2) == Result(2, "indeterminate", False)
    assert not client.mock_calls
    assert _collect(client, tmp_path, None) == Result(None, "indeterminate", False)


@pytest.mark.parametrize(
    "events,code,verdict", [(SUCCESS, 0, "indeterminate"), (TIMEOUT, 1, "failed")]
)
def test_interrupted(tmp_path: Path, events: bytes, code: int, verdict: str) -> None:
    """Receiving a terminal record cannot establish clean log exhaustion."""
    client = _client(events)
    logs = client.logs.collect.return_value.__enter__.return_value

    def broken() -> Iterator[LogBatch]:
        yield from logs.__iter__.return_value
        raise TransportError("lost")

    logs.__iter__.side_effect = broken
    result = _collect(client, tmp_path, code)
    assert result.workload_verdict == verdict and not result.evidence_complete
    assert (tmp_path / "events.jsonl").read_bytes() == events


@pytest.mark.parametrize(
    "event",
    [
        LogFound(2, PATH, 0),
        LogData(1, 10, SUCCESS[9:], PATH),
        LogRotated(1, 9),
        LogError("read failed"),
        LogData(2, 9, SUCCESS[9:], PATH),
    ],
)
def test_discontinuity(tmp_path: Path, event: LogEvent) -> None:
    """Require one contiguous, error-free file."""
    client = _client()
    batches = (
        client.logs.collect.return_value.__enter__.return_value.__iter__.return_value
    )
    batches.insert(1, LogBatch((event,), "gap"))
    assert _collect(client, tmp_path) == Result(0, "indeterminate", False)
    assert (tmp_path / "events.jsonl").read_bytes() == SUCCESS[:9]


@pytest.mark.parametrize("wrong", [b"bad", DATA[:-1], DATA + b"x"])
def test_corruption(tmp_path: Path, wrong: bytes) -> None:
    """A confirmed size or content mismatch is conclusive."""
    client = _client(data=wrong)
    assert _collect(client, tmp_path) == Result(0, "failed", False)
    if len(wrong) > len(DATA):
        client.files.read.return_value.__enter__.return_value.__iter__.assert_not_called()


def test_transfer(tmp_path: Path) -> None:
    """A partial download says nothing about corruption."""
    client = _client()

    def broken() -> Iterator[bytes]:
        yield DATA[:1]
        raise TransportError("lost")

    client.files.read.return_value.__enter__.return_value.__iter__.side_effect = broken
    assert _collect(client, tmp_path) == Result(0, "indeterminate", False)
    assert not (tmp_path / "artifacts/data.bin").exists()


def test_late(tmp_path: Path) -> None:
    """A worker that outlives collection cannot publish evidence."""
    client = _client()
    release, done = Event(), Event()

    def blocked() -> Iterator[bytes]:
        release.wait(5)
        yield DATA

    file = client.files.read.return_value
    file.__enter__.return_value.__iter__.side_effect = blocked
    file.__exit__.side_effect = lambda *_: done.set()
    result = collect(client, WORK, REMOTE, tmp_path, 0, timeout_seconds=0.2)
    release.set()
    assert done.wait(2)
    assert result == Result(0, "indeterminate", False)
    assert not (tmp_path / "artifacts/data.bin").exists()


def test_complete_failure(tmp_path: Path) -> None:
    """Reported failures need no artifact."""
    client = _client(TIMEOUT)
    assert _collect(client, tmp_path, 1) == Result(1, "failed", True)
    client.files.read.assert_not_called()


def test_stalled_logs(tmp_path: Path) -> None:
    """A blocking read after a complete batch cannot erase an operation failure."""
    client = _client(TIMEOUT)
    logs = client.logs.collect.return_value.__enter__.return_value
    release = Event()

    def blocked() -> Iterator[LogBatch]:
        yield from logs.__iter__.return_value
        release.wait(5)

    logs.__iter__.side_effect = blocked
    try:
        result = collect(client, WORK, REMOTE, tmp_path, 1, timeout_seconds=0.2)
        assert result == Result(1, "failed", False)
    finally:
        release.set()


def test_event_bound(tmp_path: Path) -> None:
    """Discard excess data without losing a previously reported failure."""
    client = _client(TIMEOUT)
    logs = client.logs.collect.return_value.__enter__.return_value
    logs.__iter__.return_value.append(
        LogBatch((LogData(1, len(TIMEOUT), b"x" * (1024 * 1024), PATH),), "excess")
    )
    assert _collect(client, tmp_path, None) == Result(None, "failed", False)
    assert (tmp_path / "events.jsonl").read_bytes() == TIMEOUT


def test_existing_events(tmp_path: Path) -> None:
    """Reserve a fresh event file before starting any remote collection."""
    saved = tmp_path / "events.jsonl"
    saved.write_bytes(TIMEOUT)
    client = _client()
    assert _collect(client, tmp_path) == Result(0, "indeterminate", False)
    assert saved.read_bytes() == TIMEOUT
    client.logs.collect.assert_not_called()


def test_corruption_after_wrong_measurement(tmp_path: Path) -> None:
    """Keep later batches so a wrong byte count cannot mask corrupt data."""
    raw = SUCCESS.replace(b'"bytes":3', b'"bytes":4')
    cut = raw.index(b"\n", raw.index(b'"measurement"')) + 1
    client = _client(raw[:cut], data=b"bad")
    logs = client.logs.collect.return_value.__enter__.return_value
    logs.__iter__.return_value.append(
        LogBatch((LogData(1, cut, raw[cut:], PATH),), "end")
    )
    result = _collect(client, tmp_path)
    assert (tmp_path / "events.jsonl").read_bytes() == raw
    assert result == Result(0, "failed", False)


def test_resume(tmp_path: Path) -> None:
    """Complete a live file without opening another local writer."""
    client = _client()
    cut = SUCCESS.index(b"\n") + 1
    live = client.logs.follow.return_value.__enter__.return_value
    live.__iter__.return_value = [
        LogBatch((LogFound(1, PATH, 0), LogData(1, 0, SUCCESS[:cut], PATH)), "live")
    ]
    final = client.logs.collect.return_value.__enter__.return_value
    final.__iter__.return_value = [
        LogBatch((LogFound(2, PATH, cut), LogData(2, cut, SUCCESS[cut:], PATH)), "end")
    ]
    local = tmp_path / "events.jsonl"
    with Observer(client, WORK, REMOTE / "events.jsonl", local) as obs:
        obs.follow(monotonic() + 2)
        assert obs.receive(monotonic() + 2)
        result = collect(
            client, WORK, REMOTE, tmp_path, 0, timeout_seconds=2, observer=obs
        )
        assert result == Result(0, "passed", True)
        client.logs.collect.assert_called_once_with([PATH], cursor="live")
        assert local.read_bytes() == SUCCESS
