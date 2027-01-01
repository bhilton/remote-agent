"""Exercise deadline decisions without depending on the agent clock."""

from threading import Event
from time import monotonic
from unittest.mock import Mock

import pytest

import supervision
from callbacks import LiveWindow
from remote_agent import Client, Process, StartRequest, TransportError
from supervision import Observation, supervise

REQUEST = StartRequest(
    request_id="attempt",
    expected_instance_id="instance",
    argv=["run"],
    timeout_seconds=1,
)
RUNNING = Mock(spec=Process, id="process", state="running")
EXITED = Mock(
    spec=Process, id="process", state="finished", outcome="exited", exit_code=0
)


@pytest.fixture
def client() -> Mock:
    """Supply a client with a normal start, wait and stop response."""
    agent = Mock(spec=Client, processes=Mock())
    agent.processes.start.return_value = RUNNING
    agent.processes.wait.return_value = EXITED
    agent.processes.stop.return_value = RUNNING
    return agent


def test_wait_until_finished(client: Mock) -> None:
    """Continue after an unfinished snapshot."""
    client.processes.wait.side_effect = [RUNNING, EXITED]
    assert supervise(client, REQUEST, reconciliation_seconds=1) == Observation(
        EXITED, False, None
    )
    client.processes.start.assert_called_once_with(REQUEST)
    client.processes.stop.assert_not_called()


def test_lost_start(client: Mock) -> None:
    """A lost submission cannot establish whether execution began."""
    client.processes.start.side_effect = TransportError("start lost")
    window = LiveWindow("fixture")
    result = supervise(client, REQUEST, reconciliation_seconds=1, window=window)
    assert window.closed.is_set()
    assert result.process is None and result.error and not result.deadline_expired
    client.processes.start.assert_called_once_with(REQUEST)
    client.processes.list.assert_not_called()
    client.processes.stop.assert_not_called()


def test_blocked_start(client: Mock) -> None:
    """Bound an unresponsive submission without a process ID."""
    release = Event()

    def blocked(request: StartRequest) -> Process:
        release.wait(3)
        return RUNNING

    client.processes.start.side_effect = blocked
    before = monotonic()
    try:
        result = supervise(client, REQUEST, reconciliation_seconds=0.05)
        assert 1 <= monotonic() - before < 2
        assert result.process is None and result.deadline_expired and result.error
        client.processes.start.assert_called_once_with(REQUEST)
        client.processes.stop.assert_not_called()
    finally:
        release.set()


@pytest.mark.parametrize("lost_stop", [False, True])
def test_late_start(
    client: Mock, monkeypatch: pytest.MonkeyPatch, lost_stop: bool
) -> None:
    """A late identity still allows a stop and independent confirmation."""
    clock = Mock(return_value=0)
    monkeypatch.setattr(supervision, "monotonic", clock)
    stopped = Event()

    def late(request: StartRequest) -> Process:
        clock.return_value = 1
        return RUNNING

    def stop(process_id: str) -> Process:
        stopped.set()
        if lost_stop:
            raise TransportError("stop lost")
        return RUNNING

    def wait(process_id: str) -> Process:
        assert stopped.wait(1)
        return EXITED

    client.processes.start.side_effect = late
    client.processes.stop.side_effect = stop
    client.processes.wait.side_effect = wait
    assert supervise(client, REQUEST, reconciliation_seconds=1) == Observation(
        EXITED, True, None
    )
    client.processes.start.assert_called_once_with(REQUEST)
    client.processes.stop.assert_called_once_with("process")


def test_blocked_wait_and_stop(client: Mock) -> None:
    """Recover even when both original observation and stop are stuck."""
    release = Event()
    stopped = Event()

    def stop(process_id: str) -> Process:
        stopped.set()
        release.wait(3)
        return RUNNING

    waiting = Event()

    def wait(process_id: str) -> Process:
        if not waiting.is_set():
            waiting.set()
            release.wait(3)
        else:
            assert stopped.wait(1)
        return EXITED

    client.processes.stop.side_effect = stop
    client.processes.wait.side_effect = wait
    before = monotonic()
    try:
        assert supervise(client, REQUEST, reconciliation_seconds=0.5) == Observation(
            EXITED, True, None
        )
        assert 1 <= monotonic() - before < 2
        client.processes.stop.assert_called_once_with("process")
    finally:
        release.set()


def test_lost_wait_preserves_process(
    client: Mock, monkeypatch: pytest.MonkeyPatch
) -> None:
    """Keep the known ID when communication fails during observation."""
    clock = Mock(return_value=0)
    monkeypatch.setattr(supervision, "monotonic", clock)

    def lost(process_id: str) -> Process:
        clock.return_value = 1
        raise TransportError("wait lost")

    client.processes.wait.side_effect = lost
    result = supervise(client, REQUEST, reconciliation_seconds=0.1)
    assert result.process is RUNNING and result.deadline_expired and result.error
    client.processes.stop.assert_called_once_with("process")


def test_exit_at_deadline(client: Mock, monkeypatch: pytest.MonkeyPatch) -> None:
    """A successful exit cannot undo controller expiry."""
    clock = Mock(return_value=0)
    monkeypatch.setattr(supervision, "monotonic", clock)

    def exit_at_deadline(process_id: str) -> Process:
        clock.return_value = 1
        return EXITED

    client.processes.wait.side_effect = exit_at_deadline
    assert supervise(client, REQUEST, reconciliation_seconds=1) == Observation(
        EXITED, True, None
    )


def test_delayed_worker(client: Mock, monkeypatch: pytest.MonkeyPatch) -> None:
    """Do not submit if scheduling already exhausted the execution budget."""
    readings = iter([0])
    monkeypatch.setattr(supervision, "monotonic", lambda: next(readings, 1))
    result = supervise(client, REQUEST, reconciliation_seconds=1)
    assert result.process is None and result.deadline_expired and result.error
    client.processes.start.assert_not_called()


def test_recovered_wait(client: Mock) -> None:
    """A lost observation can be recovered using the same process ID."""
    client.processes.wait.side_effect = [TransportError("wait lost"), EXITED]
    assert supervise(client, REQUEST, reconciliation_seconds=1) == Observation(
        EXITED, False, None
    )
    client.processes.start.assert_called_once_with(REQUEST)
    client.processes.stop.assert_not_called()


def test_finished_stop(client: Mock, monkeypatch: pytest.MonkeyPatch) -> None:
    """A finished stop snapshot confirms exit even if wait is stuck."""
    clock = Mock(return_value=0)
    monkeypatch.setattr(supervision, "monotonic", clock)
    waiting, release = Event(), Event()

    def late(request: StartRequest) -> Process:
        clock.return_value = 1
        return RUNNING

    def stop(process_id: str) -> Process:
        assert waiting.wait(1)
        return EXITED

    def wait(process_id: str) -> Process:
        waiting.set()
        release.wait(3)
        return RUNNING

    client.processes.start.side_effect = late
    client.processes.stop.side_effect = stop
    client.processes.wait.side_effect = wait
    try:
        assert supervise(client, REQUEST, reconciliation_seconds=1) == Observation(
            EXITED, True, None
        )
    finally:
        release.set()


def test_missed_reconciliation(client: Mock, monkeypatch: pytest.MonkeyPatch) -> None:
    """A scheduling delay past both deadlines still requires a stop attempt."""
    clock = Mock(return_value=0)
    monkeypatch.setattr(supervision, "monotonic", clock)
    stopped = Event()

    def delayed(process_id: str) -> Process:
        clock.return_value = 20
        return RUNNING

    def stop(process_id: str) -> Process:
        stopped.set()
        return RUNNING

    client.processes.wait.side_effect = delayed
    client.processes.stop.side_effect = stop
    result = supervise(client, REQUEST, reconciliation_seconds=10)
    assert result.process is RUNNING and result.deadline_expired and result.error
    assert stopped.wait(1)
    client.processes.stop.assert_called_once_with("process")
    client.processes.start.assert_called_once_with(REQUEST)


def test_blocked_recovery(client: Mock) -> None:
    """Keep the submission error when history lookup exhausts the budget."""
    release = Event()
    client.processes.start.side_effect = TransportError("start reply lost")

    def blocked(*, after: str | None) -> Mock:
        release.wait(5)
        return Mock(processes=[], next=None)

    client.processes.list.side_effect = blocked
    try:
        result = supervise(
            client, REQUEST, reconciliation_seconds=0.1, recover_start=True
        )
        assert result.deadline_expired and result.process is None
        assert result.error and "start reply lost" in result.error
        client.processes.start.assert_called_once()
    finally:
        release.set()
