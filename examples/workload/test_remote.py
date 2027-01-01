"""Check remote deployment and keep process and workload outcomes independent."""

from dataclasses import replace
from pathlib import Path
from unittest.mock import Mock, call

import pytest

import evidence
import supervision
from framework import Result
from remote import RemoteResult, run_remote
from remote_agent import (
    AgentInfo,
    Client,
    Process,
    TransportError,
    VersionMismatchError,
)
from supervision import Observation

INFO = AgentInfo(
    version="1",
    os="linux",
    arch="arm64",
    boot_mode="normal",
    process_containment="cgroup",
    instance_id="original",
    request_index_complete=True,
    process_containment_available=True,
    process_cleanup_ready=True,
)
DESCRIPTION = Path(__file__).with_name("workload.json")


@pytest.fixture
def client(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Mock:
    """Prepare local inputs and isolate deployment from the network."""
    agent = Mock(spec=Client, files=Mock())
    agent.inspect.return_value = INFO
    agent.require_version.side_effect = Client.require_version
    process = Mock(
        spec=Process,
        state="finished",
        outcome="exited",
        exit_code=0,
        cleanup="confirmed",
        stop=None,
    )
    monkeypatch.setattr(
        supervision, "supervise", Mock(return_value=Observation(process, False, None))
    )
    monkeypatch.setattr(
        evidence, "collect", Mock(return_value=Result(0, "passed", True))
    )
    (tmp_path / "workload").write_bytes(DESCRIPTION.read_bytes())
    (tmp_path / "executor").write_bytes(b"native")
    return agent


def _run(
    client: Mock,
    tmp_path: Path,
    root: str = "/work",
    *,
    timeout: int = 10,
    reconciliation: float = 10,
    collection: float = 30,
) -> RemoteResult:
    return run_remote(
        client=client,
        workload=tmp_path / "workload",
        executors={
            ("linux", "arm64"): tmp_path / "executor",
            ("windows", "amd64"): tmp_path / "executor",
        },
        remote_root=root,
        output_dir=tmp_path / "local",
        expected_version="1",
        expected_boot_mode="normal",
        expected_containment="job_object"
        if client.inspect.return_value.os == "windows"
        else "cgroup",
        timeout_seconds=timeout,
        reconciliation_seconds=reconciliation,
        evidence_seconds=collection,
    )


@pytest.mark.parametrize(
    "info",
    [
        replace(INFO, version="2"),
        replace(INFO, boot_mode="recovery"),
        replace(INFO, process_containment="process_group"),
        replace(INFO, instance_id=None),
        replace(INFO, request_index_complete=None),
        replace(INFO, process_containment_available=False),
        replace(INFO, process_cleanup_ready=None),
        replace(INFO, arch="amd64"),
    ],
)
def test_preflight(client: Mock, tmp_path: Path, info: AgentInfo) -> None:
    """Reject a mismatched, unready or unsupported target before writes."""
    client.inspect.return_value = info
    with pytest.raises((ValueError, VersionMismatchError)):
        _run(client, tmp_path)
    assert not client.files.mock_calls and not (tmp_path / "local").exists()


@pytest.mark.parametrize(
    "root", ["relative", "//work", "/a/../b", "/a*", "/a[", "/a?", r"/a\b"]
)
def test_literal_paths(client: Mock, tmp_path: Path, root: str) -> None:
    """Reject paths that could name other attempts during log collection."""
    with pytest.raises(ValueError):
        _run(client, tmp_path, root)
    assert not client.files.mock_calls


def test_fresh_directories(client: Mock, tmp_path: Path) -> None:
    """A lost creation reply leaves both paths off limits for reuse."""
    client.files.mkdir.side_effect = TransportError("lost reply")
    with pytest.raises(TransportError):
        _run(client, tmp_path)
    with pytest.raises(FileExistsError):
        _run(client, tmp_path)
    assert client.files.mock_calls == [call.mkdir("/work/example-001", exclusive=True)]
    assert isinstance(supervision.supervise, Mock)
    supervision.supervise.assert_not_called()


def test_windows(client: Mock, tmp_path: Path) -> None:
    """Use native paths and the exact description validated before upload."""
    client.inspect.return_value = replace(
        INFO, os="windows", arch="amd64", process_containment="job_object"
    )
    workload = tmp_path / "workload"
    raw = workload.read_bytes()
    workload.write_bytes(raw.replace(b"example-001", b"CoN"))
    with pytest.raises(ValueError):
        _run(client, tmp_path, r"C:\jobs")
    assert not client.files.mock_calls
    workload.write_bytes(raw)
    client.files.mkdir.side_effect = lambda *a, **kw: workload.write_bytes(b"changed")
    result = _run(client, tmp_path, r"C:\my jobs")
    parent = r"C:\my jobs\example-001"
    client.files.mkdir.assert_called_once_with(parent, exclusive=True)
    client.files.write.assert_any_call(parent + r"\workload.json", raw)
    client.files.write.assert_any_call(parent + r"\executor.exe", b"native", mode=None)
    assert isinstance(supervision.supervise, Mock)
    request = supervision.supervise.call_args.args[1]
    assert request.argv == (
        parent + r"\executor.exe",
        "--workload",
        parent + r"\workload.json",
        "--output-dir",
        parent + r"\output",
    )
    assert request.expected_instance_id == "original" and request.timeout_seconds == 10
    assert result.request_id == request.request_id and result.success
    assert result.callbacks is None and result.live_error is None


@pytest.mark.parametrize(
    ("outcome", "code", "cleanup", "expired", "success"),
    [
        ("exited", 0, "confirmed", False, True),
        ("exited", 0, "unconfirmed", False, False),
        ("exited", 0, None, False, False),
        ("exited", None, "confirmed", False, False),
        ("stopped", 0, "confirmed", False, False),
        ("timed_out", 0, "confirmed", False, False),
        ("exited", 0, "confirmed", True, False),
    ],
)
def test_outcomes(
    client: Mock,
    tmp_path: Path,
    outcome: str,
    code: int | None,
    cleanup: str | None,
    expired: bool,
    success: bool,
) -> None:
    """Passing events alone cannot prove the attempt succeeded."""
    process = Mock(
        spec=Process,
        state="finished",
        outcome=outcome,
        exit_code=code,
        cleanup=cleanup,
        stop=None,
    )
    assert isinstance(supervision.supervise, Mock)
    supervision.supervise.return_value = Observation(process, expired, None)
    result = _run(client, tmp_path)
    client.files.write.assert_any_call(
        "/work/example-001/executor", b"native", mode=0o755
    )
    assert result.process is process and result.deadline_expired == expired
    assert result.success == success
    assert isinstance(evidence.collect, Mock)
    assert evidence.collect.call_args.args[-1] == code


def test_unresolved(client: Mock, tmp_path: Path) -> None:
    """Preserve the request identity and skip evidence until completion."""
    assert isinstance(supervision.supervise, Mock)
    supervision.supervise.return_value = Observation(None, True, "unknown")
    result = _run(client, tmp_path)
    assert result.error == "unknown" and result.request_id and not result.success
    assert result.workload_verdict == "indeterminate" and not result.evidence_complete
    assert isinstance(evidence.collect, Mock)
    evidence.collect.assert_not_called()


def test_invalid_budgets(client: Mock, tmp_path: Path) -> None:
    """Validate all budgets before creating either directory."""
    with pytest.raises(ValueError):
        _run(client, tmp_path, timeout=0)
    with pytest.raises(ValueError):
        _run(client, tmp_path, reconciliation=float("inf"))
    with pytest.raises(ValueError):
        _run(client, tmp_path, collection=float("nan"))
    assert not client.files.mock_calls


@pytest.mark.parametrize(
    "result", [Result(0, "failed", False), Result(0, "indeterminate", False)]
)
def test_evidence_required(client: Mock, tmp_path: Path, result: Result) -> None:
    """A clean exit cannot override a failed or incomplete workload."""
    assert isinstance(evidence.collect, Mock)
    evidence.collect.return_value = result
    attempt = _run(client, tmp_path)
    assert attempt.workload_verdict == result.workload_verdict
    assert not attempt.evidence_complete and not attempt.success


def test_execution_wait_limit(
    client: Mock, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    """A platform wait limit must prevent deployment before submission."""
    monkeypatch.setattr("remote.TIMEOUT_MAX", 60)
    with pytest.raises(ValueError):
        _run(client, tmp_path, timeout=61)
    assert not client.files.mock_calls and not (tmp_path / "local").exists()
