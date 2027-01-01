"""Check admission of the two-phase reference workload."""

import json
from dataclasses import replace
from pathlib import Path
from threading import Event
from unittest.mock import MagicMock, Mock

import pytest

import prepared
import prepared_evidence
from remote_agent import AgentInfo, StartRequest, TransportError

LINUX = AgentInfo(
    version="1",
    os="linux",
    arch="amd64",
    boot_mode="normal",
    process_containment="cgroup",
    instance_id="first",
    request_index_complete=True,
    process_containment_available=True,
    process_cleanup_ready=True,
)
WINDOWS = replace(LINUX, os="windows", process_containment="job_object")


def _finished(request: StartRequest, cleanup: str | None) -> Mock:
    return Mock(
        id=request.request_id,
        request_id=request.request_id,
        argv=request.argv,
        timeout_seconds=request.timeout_seconds,
        state="finished",
        outcome="exited",
        exit_code=0,
        cleanup=cleanup,
        stop=None,
        leftover_children_stopped=0,
    )


@pytest.fixture
def client(monkeypatch: pytest.MonkeyPatch) -> Mock:
    """Start from successful Linux commands and matching evidence."""
    client = Mock()
    client.inspect.return_value = LINUX
    client.processes.start.side_effect = lambda request: _finished(request, "confirmed")
    monkeypatch.setattr(
        prepared_evidence,
        "collect",
        Mock(return_value=Mock(complete=True, verdict="passed")),
    )
    return client


def _run(client: Mock, *, windows: bool = False, setup: float = 5) -> prepared.Attempt:
    return prepared.run_prepared(
        client=client,
        executor=Path(__file__),
        remote_root=r"C:\work" if windows else "/work",
        target=("windows" if windows else "linux", "amd64"),
        expected_version="1",
        expected_boot_mode="normal",
        manifest_url="https://example.org/workload.yaml",
        digest="a" * 64,
        setup_seconds=setup,
        reconciliation_seconds=1,
    )


@pytest.mark.parametrize(
    "outcome, code", [("exited", 0), ("exited", 1), ("interrupted", None)]
)
def test_windows(client: Mock, outcome: str, code: int | None) -> None:
    """A missing cleanup field alone cannot confirm Windows termination."""
    client.inspect.return_value = WINDOWS

    def start(request: StartRequest) -> Mock:
        process = _finished(request, None)
        process.outcome, process.exit_code = outcome, code
        return process

    client.processes.start.side_effect = start
    result = _run(client, windows=True)
    assert result.prepare.evidence.complete
    assert result.success == (code == 0)
    assert result.prepare.cleanup == ("confirmed" if code == 0 else None)
    assert client.processes.start.call_count == (2 if code == 0 else 1)


@pytest.mark.parametrize("source", ["none", "initial", "cleanup"])
def test_cleanup(client: Mock, source: str) -> None:
    """Only a stop first revealed on reread warrants the cleanup diagnostic."""
    stop = None if source == "none" else Mock()

    def start(request: StartRequest) -> Mock:
        first = _finished(request, "unconfirmed")
        if source == "initial":
            first.stop = stop
        latest = _finished(request, "confirmed")
        latest.stop = stop
        client.processes.get.return_value = latest
        return first

    client.processes.start.side_effect = start
    result = _run(client)
    assert result.prepare.process and result.prepare.process.cleanup == "unconfirmed"
    assert result.prepare.cleanup == "confirmed"
    assert result.prepare.observed_stop is stop
    assert result.prepare.error == (
        "stop recorded during cleanup" if source == "cleanup" else None
    )
    assert result.success == (stop is None)
    assert client.processes.start.call_count == (2 if stop is None else 1)


@pytest.mark.parametrize("match", ["absent", "duplicate", "argv", "timeout_seconds"])
def test_lost_run(client: Mock, match: str) -> None:
    """An unknown submission retains its original failure and blocks reuse."""

    def start(request: StartRequest) -> Mock:
        process = _finished(request, "confirmed")
        if request.argv and request.argv[1] == "prepare":
            return process
        if match in ("argv", "timeout_seconds"):
            setattr(process, match, None)
        client.processes.list.side_effect = [
            Mock(processes=[] if match == "absent" else [process], next="more"),
            Mock(processes=[process] if match == "duplicate" else [], next=None),
        ]
        raise TransportError("lost submission")

    client.processes.start.side_effect = start
    result = _run(client)
    assert not result.success and result.run and result.run.cleanup is None
    assert result.run.error and "lost submission" in result.run.error
    assert client.processes.start.call_count == 2
    client.processes.stop.assert_not_called()


def test_replacement(client: Mock) -> None:
    """Another serving instance cannot receive run."""
    client.inspect.side_effect = [LINUX, replace(LINUX, instance_id="next")]
    result = _run(client)
    assert result.prepare.success and result.error and result.run is None
    client.processes.start.assert_called_once()


def test_stalled_inspection(client: Mock) -> None:
    """Even after a late second inspection the worker cannot launch run."""
    gate, finished = Event(), Event()

    def inspect() -> AgentInfo:
        if client.inspect.call_count == 2:
            gate.wait(5)
            finished.set()
        return LINUX

    client.inspect.side_effect = inspect
    try:
        result = _run(client, setup=0.25)
        assert result.prepare.success and result.run is None and result.error
        assert not finished.is_set()
    finally:
        gate.set()
    assert finished.wait(1)
    client.processes.start.assert_called_once()


def test_conflicting_cleanup(client: Mock) -> None:
    """A reread of another command cannot authorize run with a recycled ID."""

    def start(request: StartRequest) -> Mock:
        latest = _finished(request, "confirmed")
        latest.argv = ("unexpected",)
        client.processes.get.return_value = latest
        return _finished(request, "unconfirmed")

    client.processes.start.side_effect = start
    result = _run(client)
    assert not result.success and result.prepare.cleanup == "unconfirmed"
    client.processes.start.assert_called_once()


def test_refuse_process_groups() -> None:
    """A runnable agent without delegation is insufficient for this workload."""
    client = Mock()
    client.inspect.return_value = replace(LINUX, process_containment="process_group")
    with pytest.raises(ValueError):
        _run(client)
    client.files.mkdir.assert_not_called()
    client.processes.start.assert_not_called()


@pytest.mark.parametrize("stopped", [False, True])
def test_lost_prepare_reply(stopped: bool) -> None:
    """Only a clean, unstopped prepare can authorize a single run."""
    client = Mock()
    client.inspect.return_value = LINUX
    requests: list[StartRequest] = []

    def start(request: StartRequest) -> Mock:
        requests.append(request)
        assert request.argv and request.expected_instance_id == "first"
        phase = request.argv[1]
        process = _finished(request, "confirmed")
        process.stop = Mock() if stopped else None
        if phase == "prepare":
            attempt = request.argv[request.argv.index("--attempt") + 1]
            raw = (
                json.dumps(
                    dict(
                        version=1,
                        attempt_id=attempt,
                        manifest_sha256="a" * 64,
                        interpreter="project/.venv/bin/python",
                        entry="project/plugin.py",
                    ),
                    separators=(",", ":"),
                )
                + "\n"
            ).encode()
            stream = MagicMock(end_offset=len(raw))
            stream.__iter__.return_value = [raw]
            client.files.read.return_value = MagicMock()
            client.files.read.return_value.__enter__.return_value = stream
            client.processes.list.side_effect = [
                Mock(processes=[], next="more"),
                Mock(processes=[process], next=None),
            ]
            raise TransportError("lost prepare reply")
        return process

    client.processes.start.side_effect = start
    result = _run(client)
    assert [r.argv[1] for r in requests if r.argv] == (
        ["prepare"] if stopped else ["prepare", "run"]
    )
    assert len({r.request_id for r in requests}) == len(requests)
    assert result.prepare.process
    assert result.prepare.observed_stop is result.prepare.process.stop
    assert not result.success  # No operation evidence for run.


def test_inner_deadlines(client: Mock) -> None:
    """Allow the executor to drain children before the agent timeout."""
    assert _run(client).success
    for call in client.processes.start.call_args_list:
        request = call.args[0]
        limit = request.argv[request.argv.index("--timeout") + 1]
        assert int(limit.removesuffix("s")) + 5 < request.timeout_seconds


@pytest.mark.parametrize("cleanup", ["confirmed", "unconfirmed"])
def test_pending_stop_blocks_run(client: Mock, cleanup: str) -> None:
    """Neither a later clean snapshot nor expiry can retract an observed stop."""
    stop = Mock()

    def start(request: StartRequest) -> Mock:
        pending = _finished(request, "unconfirmed")
        pending.stop = stop
        if cleanup == "confirmed":
            client.processes.get.side_effect = [pending, _finished(request, cleanup)]
        else:
            client.processes.get.return_value = pending
        return _finished(request, "unconfirmed")

    client.processes.start.side_effect = start
    result = _run(client)
    assert result.run is None and not result.prepare.success
    assert result.prepare.process and result.prepare.process.stop is None
    assert result.prepare.observed_stop is stop
    assert result.prepare.cleanup == cleanup and result.prepare.evidence.complete
    assert not result.prepare.deadline_expired
    assert result.prepare.error == "stop recorded during cleanup"
    client.processes.start.assert_called_once()
