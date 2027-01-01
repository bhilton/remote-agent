"""Deploy a reference executor and authorize at most one run after preparation."""

import os
from collections.abc import Callable
from concurrent.futures import Future
from dataclasses import dataclass, replace
from pathlib import Path, PurePath
from threading import TIMEOUT_MAX, Thread
from time import monotonic

import prepared_evidence
import supervision
from remote import _attempt, ready_instance
from remote_agent import (
    Client,
    Process,
    RemoteAgentError,
    StartRequest,
    Stop,
    new_request_id,
)

# Allow five seconds for executor cleanup plus startup and reporting time
# before the outer deadline can interrupt that cleanup.
_OUTER_MARGIN = 10


@dataclass(frozen=True)
class Phase:
    """Preserve command outcome independently of evidence and later cleanup."""

    request_id: str
    process: Process | None
    deadline_expired: bool
    error: str | None
    evidence: prepared_evidence.Evidence
    cleanup: str | None
    observed_stop: Stop | None

    @property
    def _passed(self) -> bool:
        return (
            self.process is not None
            and self.process.state == "finished"
            and self.process.outcome == "exited"
            and self.process.exit_code == 0
            and self.observed_stop is None
            and self.process.leftover_children_stopped == 0
            and not self.deadline_expired
            and self.error is None
            and self.evidence.complete
            and self.evidence.verdict == "passed"
        )

    @property
    def success(self) -> bool:
        """Require both the command and evidence to pass with verified drain."""
        return self._passed and self.cleanup == "confirmed"


@dataclass(frozen=True)
class Attempt:
    """Retain both commands, or the reason the second was withheld."""

    attempt: str
    workspace: PurePath
    prepare: Phase
    run: Phase | None = None
    error: str | None = None

    @property
    def success(self) -> bool:
        """Require both phases to pass."""
        return self.prepare.success and self.run is not None and self.run.success


def _bounded[T](operation: Callable[[], T], seconds: float) -> T:
    # Only setup and inspection run here. A stalled call may outlive the
    # caller, so this worker must never have authority to submit commands.
    deadline = monotonic() + seconds
    reply: Future[T] = Future()

    def invoke() -> None:
        try:
            reply.set_result(operation())
        except Exception as exc:
            reply.set_exception(exc)

    Thread(target=invoke, daemon=True).start()
    value = reply.result(timeout=max(0, deadline - monotonic()))
    if monotonic() >= deadline:
        raise TimeoutError("setup deadline expired")
    return value


def run_prepared(
    *,
    client: Client,
    executor: Path,
    remote_root: str,
    target: tuple[str, str],
    expected_version: str,
    expected_boot_mode: str,
    manifest_url: str,
    digest: str,
    prepare_seconds: int = 90,
    run_seconds: int = 60,
    setup_seconds: float = 30,
    reconciliation_seconds: float = 10,
    evidence_seconds: float = 10,
) -> Attempt:
    """Raise on setup failure, then report each submission even after reply loss."""
    # Validate both agent limits before prepare can create remote state.
    for timeout in (prepare_seconds, run_seconds):
        if (
            type(timeout) is not int
            or not 0 < timeout <= min(TIMEOUT_MAX, 315_360_000) - _OUTER_MARGIN
        ):
            raise ValueError("invalid execution timeout")
    for seconds in (setup_seconds, reconciliation_seconds, evidence_seconds):
        if isinstance(seconds, bool) or not 0 < seconds <= TIMEOUT_MAX:
            raise ValueError("invalid observation budget")
    if target not in (("linux", "amd64"), ("linux", "arm64"), ("windows", "amd64")):
        raise ValueError("unsupported target")

    windows = target[0] == "windows"
    attempt = new_request_id()
    parent = _attempt(remote_root, attempt, windows)
    program = str(parent / ("workload.exe" if windows else "workload"))
    workspace = parent / "workspace"

    def inspect() -> str:
        info = client.inspect()
        client.require_version(info, expected_version)
        instance = ready_instance(
            info, expected_boot_mode, "job_object" if windows else "cgroup"
        )
        if instance is None or (info.os, info.arch) != target:
            raise ValueError("unexpected target environment or agent not ready")
        return instance

    def deploy() -> str:
        instance = inspect()
        with executor.open("rb") as binary:
            client.files.mkdir(str(parent), exclusive=True)
            client.files.write(
                program,
                binary,
                size=os.fstat(binary.fileno()).st_size,
                mode=None if windows else 0o755,
            )
        return instance

    instance = _bounded(deploy, setup_seconds)

    def execute(phase: str, timeout: int) -> Phase:
        request = StartRequest(
            request_id=new_request_id(),
            expected_instance_id=instance,
            argv=(
                program,
                phase,
                "--workspace",
                str(workspace),
                "--attempt",
                attempt,
                "--sha256",
                digest,
                "--timeout",
                f"{timeout}s",
                *(("--manifest", manifest_url) if phase == "prepare" else ()),
            ),
            timeout_seconds=timeout + _OUTER_MARGIN,
        )
        observed = supervision.supervise(
            client,
            request,
            reconciliation_seconds=reconciliation_seconds,
            recover_start=True,
        )
        process = observed.process
        error = observed.error
        cleanup = None
        observed_stop = process.stop if process else None
        if process is not None:
            if not supervision.matches(request, process):
                error = error or "command identity changed"
            elif not windows and process.state == "finished":
                cleanup = process.cleanup
                if observed.cleanup_until is not None:
                    latest = supervision.recheck_cleanup(
                        client, request, process, observed.cleanup_until
                    )
                    cleanup = latest.status
                    observed_stop = latest.observed_stop
                    # An initial stop vetoes admission without a new cleanup error.
                    if process.stop is None and observed_stop is not None:
                        error = error or "stop recorded during cleanup"

        evidence = prepared_evidence.collect(
            client, workspace, phase, attempt, digest, evidence_seconds
        )
        result = Phase(
            request.request_id,
            process,
            observed.deadline_expired,
            error,
            evidence,
            cleanup,
            observed_stop,
        )
        # The Windows agent omits cleanup. Only this executor's success
        # contract plus matching evidence can establish successful drain.
        if windows and result._passed:
            return replace(result, cleanup="confirmed")
        return result

    prepare = execute("prepare", prepare_seconds)
    if not prepare.success:
        return Attempt(attempt, workspace, prepare)
    try:
        if _bounded(inspect, setup_seconds) != instance:
            raise ValueError("agent instance changed")
    except (RemoteAgentError, ValueError, TimeoutError) as exc:
        return Attempt(
            attempt, workspace, prepare, error=str(exc) or "inspection expired"
        )
    return Attempt(attempt, workspace, prepare, execute("run", run_seconds))
