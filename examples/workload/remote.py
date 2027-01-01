"""Deploy and supervise one workload through a caller-owned agent client."""

import ntpath
import re
from collections.abc import Callable, Mapping
from concurrent.futures import ThreadPoolExecutor
from contextlib import nullcontext
from dataclasses import dataclass
from pathlib import Path, PurePath, PurePosixPath, PureWindowsPath
from threading import TIMEOUT_MAX
from time import monotonic

import evidence
import supervision
from callbacks import CallbackResult, Delivery, LiveWindow
from framework import Result, Workload, WorkloadEvent
from observer import Observer
from remote_agent import AgentInfo, Client, Process, StartRequest, Stop, new_request_id


@dataclass(frozen=True)
class RemoteResult(Result):
    """Keep the execution snapshot separate from later cleanup confirmation."""

    request_id: str
    process: Process | None
    cleanup: str | None
    observed_stop: Stop | None
    deadline_expired: bool
    error: str | None
    success: bool
    callbacks: CallbackResult | None
    live_error: str | None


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


def ready_instance(
    info: AgentInfo, expected_boot_mode: str | None, expected_containment: str | None
) -> str | None:
    """Return the serving instance only in the expected, ready environment."""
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
        return None
    return info.instance_id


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
    on_event: Callable[[WorkloadEvent], None] | None = None,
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
    instance = ready_instance(info, expected_boot_mode, expected_containment)
    if instance is None:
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
        expected_instance_id=instance,
        argv=(program, "--workload", description, "--output-dir", str(output)),
        timeout_seconds=timeout_seconds,
    )
    output_dir.mkdir()
    client.files.mkdir(str(parent), exclusive=True)
    client.files.write(description, raw)
    client.files.write(program, binary, mode=None if windows else 0o755)

    return _run_prepared(
        client,
        work,
        request,
        output,
        output_dir,
        expected_containment=expected_containment,
        reconciliation_seconds=reconciliation_seconds,
        evidence_seconds=evidence_seconds,
        on_event=on_event,
    )


def _run_prepared(
    client: Client,
    work: Workload,
    request: StartRequest,
    output: PurePath,
    output_dir: Path,
    *,
    expected_containment: str,
    reconciliation_seconds: float,
    evidence_seconds: float,
    on_event: Callable[[WorkloadEvent], None] | None,
    window: LiveWindow | None = None,
) -> RemoteResult:
    result = Result(None, "indeterminate", False)
    observed = None
    live_error = None
    delivery = Delivery(on_event) if on_event is not None else None
    try:
        with (
            Observer(
                client,
                work,
                output / "events.jsonl",
                output_dir / "events.jsonl",
                offer=delivery.offer,
            )
            if delivery is not None
            else nullcontext()
        ) as observer:
            if observer is None:
                observed = supervision.supervise(
                    client, request, reconciliation_seconds=reconciliation_seconds
                )
            else:
                observer.follow(monotonic() + evidence_seconds)
                observed = _observe_live(
                    client,
                    request,
                    reconciliation_seconds,
                    observer,
                    window or LiveWindow(work.attempt_id),
                )
                if observer.live_error is not None:
                    live_error = str(observer.live_error)
            process = observed.process
            cleanup = process.cleanup if process else None
            observed_stop = process.stop if process else None
            if process and process.state == "finished":
                if (
                    expected_containment == "cgroup"
                    and observed.cleanup_until is not None
                ):
                    latest = supervision.recheck_cleanup(
                        client, request, process, observed.cleanup_until
                    )
                    cleanup = latest.status
                    observed_stop = latest.observed_stop
                result = evidence.collect(
                    client,
                    work,
                    output,
                    output_dir,
                    process.exit_code,
                    timeout_seconds=evidence_seconds,
                    observer=observer,
                )
    except OSError:
        if observed is None:
            raise
        # Closing the event file can retry a failed flush after evaluation.
        # Preserve conclusive failures and the execution outcome.
        result = Result(
            process.exit_code if process and process.state == "finished" else None,
            "failed" if result.workload_verdict == "failed" else "indeterminate",
            False,
        )
    finally:
        callbacks = delivery.finish() if delivery is not None else None

    # A stopped command can return zero. A request alone can also arrive
    # after a natural exit, when it no longer affects the completed work.
    success = (
        process is not None
        and process.state == "finished"
        and process.outcome == "exited"
        and process.exit_code == 0
        and cleanup != "unconfirmed"
        and (expected_containment != "cgroup" or cleanup == "confirmed")
        and not observed.deadline_expired
        and observed.error is None
        and result.workload_verdict == "passed"
        and result.evidence_complete
        and live_error is None
        and (callbacks is None or callbacks.complete)
    )
    return RemoteResult(
        result.exit_code,
        result.workload_verdict,
        result.evidence_complete,
        request.request_id,
        process,
        cleanup,
        observed_stop,
        observed.deadline_expired,
        observed.error,
        success,
        callbacks,
        live_error,
    )


def _observe_live(
    client: Client,
    request: StartRequest,
    reconciliation_seconds: float,
    observer: Observer,
    window: LiveWindow,
) -> supervision.Observation:
    with ThreadPoolExecutor(max_workers=1) as pool:
        live = pool.submit(observer.observe_until, window.closed)
        try:
            observed = supervision.supervise(
                client,
                request,
                reconciliation_seconds=reconciliation_seconds,
                window=window,
            )
        finally:
            # Also retire the reader if supervision fails before submission.
            window.close()
        # Transfer exclusive ownership back before draining the same file.
        live.result()
        return observed
