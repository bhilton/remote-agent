"""Deploy and supervise one workload through a caller-owned agent client."""

import ntpath
import re
from collections.abc import Mapping
from dataclasses import dataclass
from pathlib import Path, PurePath, PurePosixPath, PureWindowsPath
from threading import TIMEOUT_MAX

import evidence
import supervision
from framework import Result, Workload
from remote_agent import Client, Process, StartRequest, new_request_id


@dataclass(frozen=True)
class RemoteResult(Result):
    """Keep the last observation even if execution or collection was incomplete."""

    request_id: str
    process: Process | None
    deadline_expired: bool
    error: str | None
    success: bool


def _attempt(root: str, name: str, windows: bool) -> PurePath:
    # logs.collect interprets paths as patterns, including Unix escapes.
    if any(c in root for c in "*?[\0") or (not windows and "\\" in root):
        raise ValueError("expected a literal target path")
    path = (PureWindowsPath if windows else PurePosixPath)(root) / name
    # PurePosixPath preserves a double slash that the agent cleans to one.
    if path.root == "//":
        raise ValueError("ambiguous POSIX root")
    if not path.is_absolute() or ".." in path.parts:
        raise ValueError("expected an absolute target path without traversal")
    if windows and (
        not re.fullmatch("[a-zA-Z]:", path.drive) or ntpath.isreserved(str(path))
    ):
        raise ValueError("expected a local Windows drive and ordinary file names")
    return path


def run_remote(
    *,
    client: Client,
    workload: Path,
    executors: Mapping[tuple[str, str], Path],
    remote_root: str,
    output_dir: Path,
    expected_version: str,
    expected_boot_mode: str,
    expected_containment: str,
    timeout_seconds: int,
    reconciliation_seconds: float = 10,
    evidence_seconds: float = 30,
) -> RemoteResult:
    """Raise on preparation failure. Return uncertainty after submission."""
    # On Windows even an agent-valid timeout can overflow a queue wait
    # after submission, leaving a running command without supervision.
    if type(timeout_seconds) is not int or not 0 < timeout_seconds <= TIMEOUT_MAX:
        raise ValueError("invalid execution timeout for this platform")
    for seconds in (reconciliation_seconds, evidence_seconds):
        if isinstance(seconds, bool) or not 0 < seconds <= TIMEOUT_MAX:
            raise ValueError("invalid reconciliation or evidence timeout")
    work, raw = Workload.load_with_bytes(workload)
    info = client.inspect()
    client.require_version(info, expected_version)
    if (
        not info.instance_id
        or not expected_boot_mode
        or info.boot_mode != expected_boot_mode
        or not expected_containment
        or info.process_containment != expected_containment
        or not info.request_index_complete
        or not info.process_containment_available
        or not info.process_cleanup_ready
    ):
        raise ValueError("unexpected target environment or agent not ready")
    windows = info.os == "windows"
    parent = _attempt(remote_root, work.attempt_id, windows)
    executor = executors.get((info.os, info.arch))
    if executor is None:
        raise ValueError(f"no executor for {info.os}/{info.arch}")
    binary = executor.read_bytes()
    program = str(parent / ("executor.exe" if windows else "executor"))
    description = str(parent / "workload.json")
    output = parent / "output"
    request = StartRequest(
        request_id=new_request_id(),
        expected_instance_id=info.instance_id,
        argv=(program, "--workload", description, "--output-dir", str(output)),
        timeout_seconds=timeout_seconds,
    )
    output_dir.mkdir()
    client.files.mkdir(str(parent), exclusive=True)
    client.files.write(description, raw)
    client.files.write(program, binary, mode=None if windows else 0o755)

    observed = supervision.supervise(
        client, request, reconciliation_seconds=reconciliation_seconds
    )
    process = observed.process
    result = Result(None, "indeterminate", False)
    success = False
    if process and process.state == "finished":
        result = evidence.collect(
            client,
            work,
            output,
            output_dir,
            process.exit_code,
            timeout_seconds=evidence_seconds,
        )
        # A stop can still produce zero and even a complete set of passing events.
        success = (
            process.outcome == "exited"
            and process.exit_code == 0
            and process.cleanup != "unconfirmed"
            and (expected_containment != "cgroup" or process.cleanup == "confirmed")
            and not observed.deadline_expired
            and observed.error is None
            and result.workload_verdict == "passed"
            and result.evidence_complete
        )
    return RemoteResult(
        result.exit_code,
        result.workload_verdict,
        result.evidence_complete,
        request.request_id,
        process,
        observed.deadline_expired,
        observed.error,
        success,
    )
