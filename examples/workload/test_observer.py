"""Check live observation and handoff with independently scripted responses."""

from collections.abc import Iterator
from pathlib import Path, PurePosixPath
from threading import Event, Thread
from time import monotonic
from unittest.mock import MagicMock, call

import pytest

from framework import Finished, Workload, WorkloadEvent
from observer import Observer
from remote_agent import (
    AgentError,
    LogBatch,
    LogData,
    LogEvent,
    LogFound,
    LogLost,
    LogTruncated,
    TransientTransportError,
    TransportError,
)

REMOTE = PurePosixPath("/work/events.jsonl")
PATH = str(REMOTE)
WORK = Workload("fixture", 3, 10)
RAW = (Path(__file__).parent / "testdata/timeout.jsonl").read_bytes()


def _batch(data: bytes, start: int = 0, number: int = 1) -> LogBatch:
    return LogBatch(
        (LogFound(number, PATH, start), LogData(number, start, data, PATH)), "saved"
    )


def _stream(*batches: LogBatch) -> MagicMock:
    stream = MagicMock()
    stream.__enter__.return_value = stream
    stream.__iter__.return_value = batches
    return stream


def test_handoff(tmp_path: Path) -> None:
    """Keep partial UTF-8, resume empty updates and rebind response numbers."""
    raw = RAW.replace(b'"sequence":2', '"extra":"é","sequence":2'.encode())
    cut = raw.index(b"\xc3") + 1

    def disconnect() -> Iterator[LogBatch]:
        yield _batch(raw[:cut])
        yield LogBatch((), "quiet")
        raise TransientTransportError("lost")

    client = MagicMock()
    first = _stream()
    first.__iter__.side_effect = disconnect
    client.logs.follow.side_effect = [
        first,
        TransientTransportError("offline"),
        _stream(LogBatch((LogFound(2, PATH, cut),), "resume")),
    ]
    client.logs.collect.return_value = _stream(_batch(raw[cut:], cut, 3))
    saved = tmp_path / "events"
    offered: list[WorkloadEvent] = []

    def offer(event: WorkloadEvent) -> None:
        assert saved.read_bytes() == (raw[:cut] if event.phase == "live" else raw)
        offered.append(event)

    with Observer(client, WORK, REMOTE, saved, offer=offer) as obs:
        end = monotonic() + 3
        obs.follow(end)
        for _ in range(3):
            assert obs.receive(end)
        assert obs.offset == cut and saved.read_bytes() == raw[:cut]
        assert (
            client.logs.follow.call_args_list[1:] == [call([PATH], cursor="quiet")] * 2
        )
        obs.stop()
        assert obs.drain(end)
        client.logs.collect.assert_called_once_with([PATH], cursor="resume")
        assert offered == obs.events
        assert [e.phase for e in obs.events] == ["live", "final", "final"]
        assert obs.live_error is None
    assert saved.read_bytes() == raw


@pytest.mark.parametrize(
    "events,complete",
    [
        ((), False),
        ((LogFound(9, PATH, len(RAW)),), True),
        ((LogFound(1, PATH, 0),), False),
        ((LogFound(1, "/other", len(RAW)),), False),
    ],
)
def test_eof(tmp_path: Path, events: tuple[LogEvent, ...], complete: bool) -> None:
    """A terminal record still requires fresh confirmation of the file."""
    client = MagicMock()
    client.logs.follow.return_value = _stream(_batch(RAW))
    client.logs.collect.return_value = _stream(LogBatch(events, "end"))
    with Observer(client, WORK, REMOTE, tmp_path / "events") as obs:
        end = monotonic() + 2
        obs.follow(end)
        assert obs.receive(end)
        assert obs.drain(end) is complete
        client.logs.follow.return_value.cancel.assert_called_once()
        assert len(obs.events) == 3


def test_rejected_cursor(tmp_path: Path) -> None:
    """A refused resume must never turn into a fresh request."""
    client = MagicMock()
    client.logs.follow.return_value = _stream(_batch(RAW))
    client.logs.collect.side_effect = AgentError(400, "invalid_cursor", "rejected")
    with Observer(client, WORK, REMOTE, tmp_path / "events") as obs:
        end = monotonic() + 2
        obs.follow(end)
        assert obs.receive(end)
        obs.stop()
        assert not obs.drain(end)
        assert not obs.drain(end)
        client.logs.collect.assert_called_once_with([PATH], cursor="saved")


@pytest.mark.parametrize("event", [LogLost(PATH, len(RAW)), LogTruncated(1)])
def test_loss(tmp_path: Path, event: LogEvent) -> None:
    """A later plausible response cannot undo a known gap."""
    client = MagicMock()
    client.logs.follow.return_value = _stream(_batch(RAW), LogBatch((event,), "bad"))
    client.logs.collect.return_value = _stream(
        LogBatch((LogFound(1, PATH, len(RAW)),), "end")
    )
    with Observer(client, WORK, REMOTE, tmp_path / "events") as obs:
        end = monotonic() + 2
        obs.follow(end)
        assert obs.receive(end)
        assert not obs.receive(end) and obs.live_error
        assert not obs.drain(end)


def test_failure_before_damage(tmp_path: Path) -> None:
    """Keep a valid operation failure before a malformed line in the same batch."""
    client = MagicMock()
    prefix = RAW.splitlines(keepends=True)[:2]
    client.logs.collect.return_value = _stream(_batch(b"".join(prefix) + b"!\n"))
    with Observer(client, WORK, REMOTE, tmp_path / "events") as obs:
        assert not obs.drain(monotonic() + 2)
        assert obs.events[-1].payload == Finished("write", "timed_out")


def test_transport(tmp_path: Path) -> None:
    """Report a permanent live error independently of a successful drain."""
    client = MagicMock()
    client.logs.follow.return_value = _stream()
    client.logs.follow.return_value.__iter__.side_effect = TransportError("lost")
    client.logs.collect.return_value = _stream(_batch(RAW))
    with Observer(client, WORK, REMOTE, tmp_path / "events") as obs:
        end = monotonic() + 2
        obs.follow(end)
        assert not obs.receive(end)
        client.logs.follow.assert_called_once()
        assert obs.drain(end) and obs.live_error


@pytest.mark.parametrize("block", ["open", "read", "send"])
def test_retire(tmp_path: Path, block: str) -> None:
    """Wake a blocked producer and discard late results even after draining."""
    client = MagicMock()
    stream = _stream()
    entered, release, closed = Event(), Event(), Event()

    def opening() -> MagicMock:
        if block == "open":
            release.wait(5)
        return stream

    def reading() -> Iterator[LogBatch]:
        entered.set()
        if block == "read":
            release.wait(5)
        while not release.is_set():
            yield LogBatch((), "queued")
        yield _batch(b"late")

    stream.__enter__.side_effect = opening
    stream.__iter__.side_effect = reading
    stream.__exit__.side_effect = lambda *_: closed.set()
    client.logs.follow.return_value = stream
    client.logs.collect.return_value = _stream(_batch(RAW))
    saved = tmp_path / "events"
    try:
        with Observer(client, WORK, REMOTE, saved) as obs:
            if block == "open":
                with pytest.raises(TimeoutError):
                    obs.follow(monotonic() + 0.2)
            else:
                obs.follow(monotonic() + 2)
                assert entered.wait(2)
                obs.stop()
                stream.cancel.assert_called_once()
            if block == "send":
                assert closed.wait(2)
            assert obs.drain(monotonic() + 2)
            release.set()
            assert closed.wait(2)
            if block == "open":
                stream.__iter__.assert_not_called()
            assert saved.read_bytes() == RAW and len(obs.events) == 3
    finally:
        release.set()


def test_live_damage(tmp_path: Path) -> None:
    """Reject a deeply nested record permanently without losing valid events."""
    client = MagicMock()
    prefix, terminal = RAW.rsplit(b"\n", 2)[:2]
    data = prefix + b"\n" + b"[" * 4000 + b"]" * 4000 + b"\n"
    client.logs.follow.return_value = _stream(_batch(data))
    tail = terminal + b"\n"
    client.logs.collect.return_value = _stream(_batch(tail, len(data)))
    with Observer(client, WORK, REMOTE, tmp_path / "events") as obs:
        end = monotonic() + 2
        obs.follow(end)
        assert not obs.receive(end) and obs.live_error
        assert not obs.receive(end)
        assert not obs.drain(end)
        assert len(obs.events) == 2
        assert (tmp_path / "events").read_bytes() == data + tail
        client.logs.follow.assert_called_once()
        client.logs.collect.assert_called_once_with([PATH], cursor="saved")


def test_rejected_live_cursor(tmp_path: Path) -> None:
    """A refused live checkpoint cannot be retried during the final drain."""

    def disconnect() -> Iterator[LogBatch]:
        yield _batch(RAW)
        raise TransientTransportError("lost")

    client = MagicMock()
    first = _stream()
    first.__iter__.side_effect = disconnect
    refused = AgentError(400, "invalid_cursor", "rejected")
    client.logs.follow.side_effect = [first, refused]
    client.logs.collect.return_value = _stream(
        LogBatch((LogFound(1, PATH, len(RAW)),), "end")
    )
    with Observer(client, WORK, REMOTE, tmp_path / "events") as obs:
        end = monotonic() + 2
        obs.follow(end)
        assert obs.receive(end)
        assert not obs.receive(end) and obs.live_error is refused
        client.logs.follow.assert_called_with([PATH], cursor="saved")
        assert not obs.drain(end)
        client.logs.collect.assert_not_called()


@pytest.mark.parametrize("failure", ["write", "flush", "gap"])
def test_uncommitted_batch(failure: str) -> None:
    """No event escapes if a later frame or flush fails."""
    client, offer = MagicMock(), MagicMock()
    start = RAW.index(b"\n") + 1
    tail = LogData(1, start + int(failure == "gap"), RAW[start:], PATH)
    client.logs.follow.return_value = _stream(
        LogBatch((*_batch(RAW[:start]).events, tail), "bad")
    )
    local = MagicMock()
    output = local.open.return_value
    output.write.side_effect = [start, 0 if failure == "write" else len(RAW) - start]
    if failure == "flush":
        output.flush.side_effect = OSError("disk full")
    with Observer(client, WORK, REMOTE, local, offer=offer) as obs:
        end = monotonic() + 2
        obs.follow(end)
        assert not obs.receive(end) and obs.live_error
        assert not obs.events
        offer.assert_not_called()


@pytest.mark.parametrize("block", ["quiet", "reopen", "backoff", "eof"])
def test_interrupt(tmp_path: Path, block: str) -> None:
    """Closing supervision retires even a reconnect without a response."""
    entered, release = Event(), Event()

    class Closed(Event):
        def wait(self, timeout: float | None = None) -> bool:
            if block == "backoff":
                entered.set()
                return super().wait(5)
            return super().wait(timeout)

    closed = Closed()
    client = MagicMock()
    first, second = _stream(), _stream()

    def reading() -> Iterator[LogBatch]:
        yield _batch(RAW)
        if block == "eof":
            entered.set()
            closed.wait(5)
            return
        if block == "quiet":
            entered.set()
            release.wait(5)
        raise TransientTransportError("lost")

    def opening() -> MagicMock:
        entered.set()
        release.wait(5)
        return second

    first.__iter__.side_effect = reading
    second.__enter__.side_effect = opening
    client.logs.follow.side_effect = [first, second]
    client.logs.collect.return_value = _stream(
        LogBatch((LogFound(2, PATH, len(RAW)),), "end")
    )
    with Observer(client, WORK, REMOTE, tmp_path / "events") as obs:
        obs.follow(monotonic() + 2)
        assert obs.receive(monotonic() + 2)
        worker = Thread(target=obs.observe_until, args=(closed,))
        worker.start()
        try:
            assert entered.wait(2)
            closed.set()
            worker.join(2)
            assert not worker.is_alive()
            assert obs.live_error is None
            first.cancel.assert_called_once()
            assert obs.drain(monotonic() + 2)
            client.logs.collect.assert_called_once_with([PATH], cursor="saved")
        finally:
            closed.set()
            release.set()
            worker.join(2)
