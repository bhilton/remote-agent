"""Exercise the local evidence policy independently of the Go writer."""

import hashlib
import json
from pathlib import Path

import pytest

from framework import (
    EventDecoder,
    Finished,
    Measurement,
    Phase,
    Result,
    Workload,
    WorkloadEvent,
    decode,
    evaluate,
    run,
)

FIXTURES = Path(__file__).parent / "testdata"
SUCCESS = (FIXTURES / "success.jsonl").read_bytes()
TIMEOUT = (FIXTURES / "timeout.jsonl").read_bytes()
DATA = bytes(range(3))
WORK = Workload("fixture", 3, 10)
UNKNOWN = Result(0, "indeterminate", False)


def _check(
    directory: Path, events: bytes, code: int = 0, data: bytes | None = DATA
) -> Result:
    (directory / "events.jsonl").write_bytes(events)
    if data is not None:
        artifact = directory / "artifacts/data.bin"
        artifact.parent.mkdir()
        artifact.write_bytes(data)
    return evaluate(WORK, directory, code)


def test_fragmented() -> None:
    """UTF-8 can straddle chunks, even inside one JSON string."""
    stream = SUCCESS.replace(b'"version"', '"note":"é","version"'.encode())
    events = list(decode((bytes([b]) for b in stream), "fixture"))
    assert len(events) == 8
    assert events[4] == Measurement(3, hashlib.sha256(DATA).hexdigest())


def test_handoff() -> None:
    """Use the phase of the LF, even when UTF-8 spans the handoff."""
    data = SUCCESS.replace(b'"version"', '"note":"é","version"'.encode())
    split = data.index("é".encode(), data.index(b"\n")) + 1
    decoder = EventDecoder(WORK)
    live = list(decoder.feed(data[:split], "live"))
    assert len(live) == 1
    final = list(decoder.feed(data[split:], "final"))
    decoder.finish()
    assert live + final == [
        WorkloadEvent("fixture", i, event, "live" if i == 1 else "final")
        for i, event in enumerate(decode([SUCCESS], "fixture"), 1)
    ]


@pytest.mark.parametrize(
    ("data", "accepted"),
    [
        (SUCCESS.replace(b'"sequence":2', b'"sequence":3'), 1),
        (SUCCESS.replace(b'"completed_bytes":3', b'"completed_bytes":1'), 1),
        (SUCCESS.replace(b'"bytes":3', b'"bytes":4'), 4),
        (SUCCESS.replace(b'"verify"', b'"write"'), 3),
        (SUCCESS + SUCCESS.splitlines(keepends=True)[-1].replace(b":8,", b":9,"), 8),
    ],
)
@pytest.mark.parametrize("phase", ["live", "final"])
def test_invalid_prefix(data: bytes, accepted: int, phase: Phase) -> None:
    """Reject the first inconsistent record before it reaches the caller."""
    events = EventDecoder(WORK).feed(data, phase)
    for sequence in range(1, accepted + 1):
        assert next(events).sequence == sequence
    with pytest.raises(ValueError):
        next(events)


@pytest.mark.parametrize("data", [SUCCESS[:-1], SUCCESS.splitlines(keepends=True)[0]])
def test_incomplete(data: bytes) -> None:
    """A partial line or missing terminal becomes an error at exhaustion."""
    decoder = EventDecoder(WORK)
    list(decoder.feed(data, "final"))
    with pytest.raises(ValueError):
        decoder.finish()


def test_failure_before_bad_tail(tmp_path: Path) -> None:
    """A malformed line in the same read must not erase a timeout."""
    data = TIMEOUT.rsplit(b"\n", 2)[0] + b"\n{\n"
    events = EventDecoder(WORK).feed(data, "live")
    assert next(events).sequence == 1
    assert next(events).payload == Finished("write", "timed_out")
    with pytest.raises(ValueError):
        next(events)
    assert _check(tmp_path, data, 1, None) == Result(1, "failed", False)


def test_limits() -> None:
    """Count LF in both limits, including a line split across chunks."""
    first = SUCCESS.splitlines(keepends=True)[0]
    padding = b" " * (16384 - len(first))
    assert len(list(decode([padding, first], "fixture"))) == 1
    with pytest.raises(ValueError):
        list(decode([padding, b" ", first], "fixture"))
    lines = [
        first.replace(b'"sequence":1', f'"sequence":{i}'.encode()).rjust(16384)
        for i in range(1, 66)
    ]
    assert len(list(decode(lines[:-1], "fixture"))) == 64
    with pytest.raises(ValueError):
        list(decode(lines, "fixture"))


@pytest.mark.parametrize(
    ("old", "new"),
    [
        (b"fixture", b"other"),
        (b'"version":1', b'"version":true'),
        (b'"version":1', b'"version":2'),
        (b'"sequence":1', b'"sequence":true'),
        (b'"sequence":2', b'"sequence":1'),
        (b'"sequence":2', b'"sequence":3'),
        (b'"payload":', b'"payload":null,"other":'),
        (b'"write"', b'"verify"'),
        (b'"completed_bytes":3', b'"completed_bytes":true'),
        (b'"completed_bytes":3', b'"completed_bytes":1'),
        (b'"total_bytes":3', b'"total_bytes":3.0'),
        (b'"bytes":3', b'"bytes":4'),
        (b"data.bin", b"../data.bin"),
        (b"progress", b"unknown"),
        (b"progress", b"\xff"),
        (b"workload_finished", b"operation_started"),
        (b'"version":1', b'"version":2,"version":1'),
        (b'"version":1', b'"note":NaN,"version":1'),
    ],
)
def test_invalid(tmp_path: Path, old: bytes, new: bytes) -> None:
    """A zero exit cannot rescue malformed or inconsistent evidence."""
    assert _check(tmp_path, SUCCESS.replace(old, new, 1)) == UNKNOWN


@pytest.mark.parametrize(
    "events",
    [
        b"",
        b"{\n",
        SUCCESS[:-1],
        SUCCESS.rsplit(b"\n", 2)[0] + b"\n",
        SUCCESS + SUCCESS.splitlines(keepends=True)[-1].replace(b":8,", b":9,"),
    ],
)
def test_terminal(tmp_path: Path, events: bytes) -> None:
    """Require one LF-terminated final event and no trailing bytes."""
    assert _check(tmp_path, events) == UNKNOWN


@pytest.mark.parametrize(
    ("code", "verdict", "complete"),
    [(0, "passed", True), (1, "indeterminate", False), (-9, "indeterminate", False)],
)
def test_reported_pass(tmp_path: Path, code: int, verdict: str, complete: bool) -> None:
    """Retain the actual exit independently of the terminal report."""
    result = _check(tmp_path, SUCCESS, code)
    assert result.exit_code == code
    assert result.workload_verdict == verdict
    assert result.evidence_complete is complete


@pytest.mark.parametrize(
    ("events", "code", "expected"),
    [
        (SUCCESS.replace(b"passed", b"failed", 1), 0, Result(0, "failed", False)),
        (TIMEOUT, 1, Result(1, "failed", True)),
        (TIMEOUT, 2, Result(2, "indeterminate", False)),
        (TIMEOUT, 0, Result(0, "failed", False)),
        (TIMEOUT[:-4], 1, Result(1, "failed", False)),
        (TIMEOUT.replace(b"timed_out", b"failed", 1), 1, Result(1, "failed", False)),
    ],
)
def test_failure(tmp_path: Path, events: bytes, code: int, expected: Result) -> None:
    """A valid failure survives later truncation. Exit 2 cannot identify output."""
    assert _check(tmp_path, events, code, None) == expected


def test_missing(tmp_path: Path) -> None:
    """Absence cannot establish corruption."""
    assert _check(tmp_path, SUCCESS, data=None) == UNKNOWN


@pytest.mark.parametrize("wrong", [b"abc", DATA[:2], DATA + b"x"])
def test_incorrect(tmp_path: Path, wrong: bytes) -> None:
    """Even a matching digest cannot vouch for incorrect bytes."""
    events = SUCCESS.replace(
        hashlib.sha256(DATA).hexdigest().encode(),
        hashlib.sha256(wrong).hexdigest().encode(),
    )
    assert _check(tmp_path, events, data=wrong) == Result(0, "failed", False)


@pytest.mark.parametrize("events", [SUCCESS[:-4], SUCCESS + b"garbage\n"])
def test_corruption_survives_invalid_tail(tmp_path: Path, events: bytes) -> None:
    """A damaged stream tail cannot erase an observed artifact failure."""
    assert _check(tmp_path, events, data=b"bad") == Result(0, "failed", False)


def test_bad_count_and_corrupt_artifact(tmp_path: Path) -> None:
    """An inconsistent measurement cannot hide confirmed file corruption."""
    events = SUCCESS.replace(b'"bytes":3', b'"bytes":4')
    assert _check(tmp_path, events, data=b"bad") == Result(0, "failed", False)


def test_mismatch(tmp_path: Path) -> None:
    """The bytes are correct but their measurement is inconsistent."""
    assert _check(tmp_path, SUCCESS.replace(b"ae4b", b"0000")) == UNKNOWN


def test_stale(tmp_path: Path) -> None:
    """Reject an existing directory before even trying to launch the binary."""
    with pytest.raises(FileExistsError):
        run(tmp_path / "absent", Path(__file__).parent / "workload.json", tmp_path)


@pytest.mark.parametrize("value", [False, True, 0, 8388609, 1.5])
def test_description(tmp_path: Path, value: object) -> None:
    """Check bounds and reject bool even though it subclasses int."""
    path = tmp_path / "workload.json"
    path.write_text(
        json.dumps(
            dict(attempt_id="test", bytes_to_write=value, operation_timeout_seconds=1)
        )
    )
    with pytest.raises(ValueError):
        Workload.load(path)


def test_extra_field(tmp_path: Path) -> None:
    """The executor and framework must reject the same unknown settings."""
    description = json.loads((Path(__file__).parent / "workload.json").read_bytes())
    description["extra"] = 1
    path = tmp_path / "workload.json"
    path.write_text(json.dumps(description))
    with pytest.raises(ValueError):
        Workload.load(path)


@pytest.mark.parametrize("status", [b"failed", b"timed_out"])
def test_verify_failed(tmp_path: Path, status: bytes) -> None:
    """Verification can fail without a measurement or artifact."""
    events = SUCCESS.splitlines(keepends=True)
    failure = events[6].replace(b":7,", b":5,").replace(b"passed", status)
    terminal = events[7].replace(b":8,", b":6,").replace(b"passed", status)
    stream = b"".join(events[:4]) + failure + terminal
    assert _check(tmp_path, stream, 1, None) == Result(1, "failed", True)


def test_out_of_order(tmp_path: Path) -> None:
    """A valid sequence number alone cannot establish operation order."""
    events = SUCCESS.splitlines(keepends=True)
    events[4], events[5] = (
        events[5].replace(b":6,", b":5,"),
        events[4].replace(b":5,", b":6,"),
    )
    assert _check(tmp_path, b"".join(events)) == UNKNOWN
