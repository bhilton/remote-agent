"""Exercise supervision and callback delivery with scripted public client calls."""

from collections.abc import Callable, Iterator
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path, PurePosixPath
from threading import Event
from time import monotonic
from unittest.mock import MagicMock, Mock

import pytest

import supervision
from callbacks import CallbackResult, Delivery, LiveWindow
from framework import Workload, WorkloadEvent
from observer import Observer
from remote import RemoteResult, _run_prepared
from remote_agent import (
    LogBatch,
    LogData,
    LogFound,
    Process,
    StartRequest,
    TransportError,
)

OUTPUT = PurePosixPath("/work/output")
PATH = str(OUTPUT / "events.jsonl")
RAW = (Path(__file__).parent / "testdata/success.jsonl").read_bytes()
REQUEST = StartRequest(
    request_id="attempt",
    expected_instance_id="instance",
    argv=["run"],
    timeout_seconds=30,
)
EXITED = Mock(
    spec=Process,
    state="finished",
    outcome="exited",
    exit_code=0,
    cleanup="confirmed",
    stop=None,
)


def _batch(data: bytes, offset: int = 0) -> LogBatch:
    return LogBatch(
        (LogFound(1, PATH, offset), LogData(1, offset, data, PATH)), "saved"
    )


def _follow(agent: MagicMock, *batches: LogBatch) -> Event:
    retired = Event()
    stream = agent.logs.follow.return_value.__enter__.return_value
    stream.cancel.side_effect = retired.set

    def live() -> Iterator[LogBatch]:
        yield from batches
        retired.wait(5)

    stream.__iter__.side_effect = live
    return retired


@pytest.fixture
def client() -> MagicMock:
    """Supply a successful process and complete final evidence."""
    agent = MagicMock()
    agent.processes.start.return_value = EXITED
    agent.logs.collect.return_value.__enter__.return_value.__iter__.return_value = [
        _batch(RAW)
    ]
    artifact = agent.files.read.return_value.__enter__.return_value
    artifact.end_offset = 3
    artifact.__iter__.return_value = [bytes(range(3))]
    return agent


def _run(
    client: MagicMock,
    local: Path,
    callback: Callable[[WorkloadEvent], None] | None,
    window: LiveWindow,
) -> RemoteResult:
    return _run_prepared(
        client,
        Workload("fixture", 3, 10),
        REQUEST,
        OUTPUT,
        local,
        expected_containment="cgroup",
        reconciliation_seconds=3,
        evidence_seconds=3,
        on_event=callback,
        window=window,
    )


@pytest.mark.parametrize("live", [False, True])
def test_delayed_cleanup(client: MagicMock, tmp_path: Path, live: bool) -> None:
    """A later process read can confirm cleanup after a passing workload."""
    facts = dict(
        id="process",
        request_id=REQUEST.request_id,
        argv=REQUEST.argv,
        timeout_seconds=REQUEST.timeout_seconds,
        stop=None,
        state="finished",
        outcome="exited",
        exit_code=0,
    )
    first = Mock(spec=Process, cleanup="unconfirmed", **facts)
    client.processes.start.return_value = first
    window = LiveWindow("fixture")
    if live:
        _follow(client)

    def reread(process_id: str) -> Process:
        assert not live or window.closed.is_set()
        return Mock(spec=Process, cleanup="confirmed", **facts)

    client.processes.get.side_effect = reread
    result = _run(client, tmp_path, Mock() if live else None, window)
    assert result.success
    assert result.process is first and first.cleanup == "unconfirmed"
    assert result.cleanup == "confirmed"
    client.processes.start.assert_called_once_with(REQUEST)
    client.processes.get.assert_called_once_with(first.id)
    client.processes.stop.assert_not_called()


def test_failed_follow(client: MagicMock, tmp_path: Path) -> None:
    """A refused follow must prevent submission."""
    client.logs.follow.side_effect = TransportError("refused")
    with pytest.raises(TransportError, match="refused"):
        _run(client, tmp_path, Mock(), LiveWindow("fixture"))
    client.processes.start.assert_not_called()


@pytest.mark.parametrize("failure", ["callback", "live"])
def test_independent_failures(client: MagicMock, tmp_path: Path, failure: str) -> None:
    """Neither reporting failure changes the verified final evidence."""
    stream = client.logs.follow.return_value.__enter__.return_value
    retired = _follow(client)
    if failure == "live":
        stream.__iter__.side_effect = TransportError("disconnected")

        def start(request: StartRequest) -> Process:
            assert retired.wait(5)
            return EXITED

        client.processes.start.side_effect = start

    def deliver(event: WorkloadEvent) -> None:
        if failure == "callback" and event.sequence == 2:
            raise RuntimeError("callback failed")

    window = LiveWindow("fixture")
    result = _run(client, tmp_path, deliver, window)
    assert window.closed.is_set()
    assert result.process is EXITED and not result.deadline_expired and not result.error
    assert result.evidence_complete and result.workload_verdict == "passed"
    assert not result.success and result.callbacks
    if failure == "live":
        assert result.live_error and "disconnected" in result.live_error
        assert result.callbacks == CallbackResult(True, 8, None)
    else:
        assert result.live_error is None and not result.callbacks.complete
        assert result.callbacks.last_delivered_sequence == 1 and result.callbacks.error


def test_blocked_callback(
    client: MagicMock, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    """Stop and save evidence before waiting for a stale live callback."""
    clock = Mock(return_value=monotonic())
    monkeypatch.setattr(supervision, "monotonic", clock)
    window = LiveWindow("fixture")
    blocked, release, stopped, joining = Event(), Event(), Event(), Event()
    prefix = b"".join(RAW.splitlines(keepends=True)[:2])
    _follow(client, _batch(prefix))
    client.logs.collect.return_value.__enter__.return_value.__iter__.return_value = [
        _batch(RAW[len(prefix) :], len(prefix))
    ]

    def start(request: StartRequest) -> Process:
        assert blocked.wait(5)
        clock.return_value += 30
        return Mock(spec=Process, id="process", state="running")

    def stop(process_id: str) -> Process:
        if window.closed.is_set():
            stopped.set()
        return EXITED

    client.processes.start.side_effect = start
    client.processes.stop.side_effect = stop
    client.processes.wait.return_value = EXITED
    claims: list[float | None] = []

    def deliver(event: WorkloadEvent) -> None:
        if event.sequence == 2:
            assert event.phase == "live"
            blocked.set()
            assert release.wait(10)
            claims.append(window.claim_until(event, 1))

    finish = Delivery.finish

    def join(worker: Delivery) -> CallbackResult:
        joining.set()
        return finish(worker)

    monkeypatch.setattr(Delivery, "finish", join)
    with ThreadPoolExecutor(max_workers=1) as pool:
        future = pool.submit(_run, client, tmp_path, deliver, window)
        try:
            assert stopped.wait(5) and joining.wait(5)
            assert (tmp_path / "events.jsonl").read_bytes() == RAW
            assert (tmp_path / "artifacts/data.bin").read_bytes() == bytes(range(3))
            assert not future.done()
        finally:
            release.set()
        result = future.result(timeout=5)
    assert claims == [None]
    assert result.deadline_expired and not result.success and result.process is EXITED
    assert result.callbacks == CallbackResult(True, 8, None)
    assert result.live_error is None and result.evidence_complete
    client.logs.collect.assert_called_once_with([PATH], cursor="saved")


def test_close_failure(
    client: MagicMock, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    """A failing close cannot discard the finished process or certify evidence."""
    _follow(client)
    close = Observer.__exit__

    def fail_close(observer: Observer, *args: object) -> None:
        close(observer, *args)
        raise OSError("flush failed")

    monkeypatch.setattr(Observer, "__exit__", fail_close)
    result = _run(client, tmp_path, Mock(), LiveWindow("fixture"))
    assert result.process is EXITED and result.exit_code == 0
    assert not result.success and not result.evidence_complete
    assert result.workload_verdict == "indeterminate"
