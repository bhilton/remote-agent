"""Exercise cgroup cleanup separately from completion and evidence collection."""

from pathlib import Path, PurePosixPath
from threading import Event
from time import monotonic
from unittest.mock import Mock

import pytest

import evidence
import supervision
from framework import Result, Workload
from remote import RemoteResult, _run_prepared
from remote_agent import (
    Client,
    Process,
    StartRequest,
    Stop,
    TransientTransportError,
    TransportError,
)

STOP = Stop(reason="client", requested_at="2027-01-01T00:00:00Z", forced=False)
REQUEST = StartRequest(
    request_id="attempt",
    expected_instance_id="instance",
    argv=["run"],
    timeout_seconds=10,
)


def _finished(cleanup: str = "confirmed") -> Mock:
    return Mock(
        spec=Process,
        id="process",
        request_id=REQUEST.request_id,
        argv=REQUEST.argv,
        timeout_seconds=REQUEST.timeout_seconds,
        stop=None,
        state="finished",
        outcome="exited",
        exit_code=0,
        cleanup=cleanup,
    )


@pytest.fixture
def client(monkeypatch: pytest.MonkeyPatch) -> Mock:
    """Supply an unconfirmed exit with passing evidence."""
    agent = Mock(spec=Client, processes=Mock())
    agent.processes.start.return_value = _finished("unconfirmed")
    agent.processes.get.return_value = _finished()
    monkeypatch.setattr(
        evidence, "collect", Mock(return_value=Result(0, "passed", True))
    )
    return agent


def _run(client: Mock, containment: str = "cgroup", budget: float = 2) -> RemoteResult:
    return _run_prepared(
        client,
        Workload("fixture", 3, 10),
        REQUEST,
        PurePosixPath("/output"),
        Path("unused"),
        expected_containment=containment,
        reconciliation_seconds=budget,
        evidence_seconds=3,
        on_event=None,
    )


@pytest.mark.parametrize(
    "field, value",
    [
        ("id", "other"),
        ("request_id", "other"),
        ("argv", ("other",)),
        ("timeout_seconds", 11),
        ("state", "running"),
        ("exit_code", 1),
        ("outcome", "stopped"),
        ("cleanup", None),
    ],
)
def test_conflict(client: Mock, field: str, value: object) -> None:
    """Ignore an unrelated or incomplete record, even when it claims success."""
    client.processes.get.return_value.stop = STOP
    setattr(client.processes.get.return_value, field, value)
    result = _run(client)
    client.processes.get.assert_called_once_with("process")
    assert not result.success and result.cleanup == "unconfirmed"
    assert result.observed_stop is None


@pytest.mark.parametrize(
    "containment,request_id,cleanup",
    [
        ("cgroup", "other", "unconfirmed"),
        ("cgroup", "attempt", "confirmed"),
        ("job_object", "attempt", "unconfirmed"),
        ("process_group", "attempt", "unconfirmed"),
    ],
)
def test_no_recheck(
    client: Mock, containment: str, request_id: str, cleanup: str
) -> None:
    """Only an unconfirmed cgroup belonging to this attempt warrants a GET."""
    first = client.processes.start.return_value
    first.request_id = request_id
    first.cleanup = cleanup
    result = _run(client, containment)
    client.processes.get.assert_not_called()
    assert result.cleanup == cleanup and result.success == (cleanup == "confirmed")


def test_retries(client: Mock) -> None:
    """Both transport loss and pending cleanup can recover."""
    client.processes.get.side_effect = [
        TransientTransportError("lost"),
        _finished("unconfirmed"),
        _finished(),
    ]
    result = _run(client)
    assert result.success and result.cleanup == "confirmed"
    assert client.processes.get.call_count == 3


@pytest.mark.parametrize("released", [True, False])
def test_unresolved(client: Mock, released: bool) -> None:
    """A permanent failure or released descendants prevent success."""
    client.processes.get.side_effect = [
        _finished("released") if released else TransportError("invalid")
    ]
    result = _run(client)
    client.processes.get.assert_called_once_with("process")
    assert result.cleanup == ("released" if released else "unconfirmed")
    assert result.evidence_complete and not result.success


@pytest.mark.parametrize(
    "finish,reply,cleanup",
    [(1, 3, "unconfirmed"), (11, 12, "unconfirmed"), (11, 11, "confirmed")],
)
def test_deadlines(
    client: Mock, monkeypatch: pytest.MonkeyPatch, finish: int, reply: int, cleanup: str
) -> None:
    """Share expiry's remaining budget, even when the reply is already queued."""
    clock = Mock(return_value=0)
    monkeypatch.setattr(supervision, "monotonic", clock)

    def start(request: StartRequest) -> Process:
        clock.return_value = finish
        return _finished("unconfirmed")

    def get(process_id: str) -> Process:
        clock.return_value = reply
        current = _finished()
        current.stop = STOP
        return current

    client.processes.start.side_effect = start
    client.processes.get.side_effect = get
    result = _run(client)
    assert result.deadline_expired == (finish >= 10)
    assert result.cleanup == cleanup
    assert result.observed_stop == (STOP if cleanup == "confirmed" else None)
    assert not result.success and result.evidence_complete
    client.processes.get.assert_called_once_with("process")


def test_blocked_read(client: Mock) -> None:
    """A stalled GET must not block evidence or accept a late answer."""
    release = Event()

    def blocked(process_id: str) -> Process:
        release.wait(4)
        return _finished()

    client.processes.get.side_effect = blocked
    before = monotonic()
    try:
        result = _run(client, budget=0.2)
        assert monotonic() - before < 2
        client.processes.get.assert_called_once_with("process")
        assert not result.success and result.cleanup == "unconfirmed"
        assert result.evidence_complete
    finally:
        release.set()


def test_pending_stop_survives_blocked_confirmation(client: Mock) -> None:
    """A stalled second GET must not erase a stop already seen during cleanup."""
    pending = _finished("unconfirmed")
    pending.stop = STOP
    release = Event()
    blocked = Event()

    def get(process_id: str) -> Process:
        if client.processes.get.call_count == 1:
            return pending
        blocked.set()
        release.wait(5)
        return _finished()

    client.processes.get.side_effect = get
    try:
        result = _run(client, budget=0.5)
        assert blocked.is_set()
        assert result.process is client.processes.start.return_value
        assert result.process and result.process.stop is None
        assert result.observed_stop == STOP
        assert result.cleanup == "unconfirmed" and not result.success
        assert not result.deadline_expired and result.evidence_complete
    finally:
        release.set()


@pytest.mark.parametrize("source", ["initial", "pending", "confirmed"])
def test_stop_does_not_revise_natural_exit(client: Mock, source: str) -> None:
    """Report a stop separately from the passing verdict and the first exit."""
    first = client.processes.start.return_value
    pending = _finished("unconfirmed")
    confirmed = _finished()
    {"initial": first, "pending": pending, "confirmed": confirmed}[source].stop = STOP
    client.processes.get.side_effect = [pending, confirmed]
    result = _run(client)
    assert result.process is not None
    assert result.process is first and first.cleanup == "unconfirmed"
    assert first.stop == (STOP if source == "initial" else None)
    assert result.observed_stop == STOP and result.cleanup == "confirmed"
    assert result.success and result.workload_verdict == "passed"
    assert result.evidence_complete and not result.deadline_expired


def test_pending_stop_survives_read_failure(client: Mock) -> None:
    """A failed confirmation does not undo a timely stop observation."""
    pending = _finished("unconfirmed")
    pending.stop = STOP
    client.processes.get.side_effect = [pending, TransportError("invalid")]
    result = _run(client)
    assert result.observed_stop == STOP and result.cleanup == "unconfirmed"
    assert result.evidence_complete and not result.success
    assert client.processes.get.call_count == 2
