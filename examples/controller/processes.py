"""Submit a tracked process and validate its identity and result."""

import sys
from dataclasses import dataclass
from threading import Event
from time import monotonic

from recovery import Backoff, CommandRecovery
from remote_agent import (
    AgentError,
    Client,
    Process,
    StartRequest,
    TLSError,
    TransientTransportError,
    TransportError,
)

DEFAULT_SUBMISSION_TIMEOUT = 300
WAIT_SECONDS = 60
SUBMISSION_UNKNOWN = (
    "Submission outcome unknown. The command may have started. "
    "Reconcile this request before authorizing new work."
)

# Only these responses guarantee that this POST launched nothing.
_REFUSALS = {
    (400, "invalid_request"),
    (403, "origin_not_allowed"),
    (403, "host_not_allowed"),
    (409, "agent_instance_changed"),
    (409, "request_id_reused"),
    (413, "request_too_large"),
    (415, "unsupported_media_type"),
    (503, "request_index_incomplete"),
    (503, "containment_unavailable"),
    (503, "cleanup_unconfirmed"),
}


class SubmissionRefused(ValueError):
    """The agent refused this attempt to submit the command."""


@dataclass(frozen=True)
class Submission:
    """A verified submission reply awaiting adoption by the controller."""

    record: Process
    recovery_label: str | None

    def report_recovery(self) -> None:
        """Report recovery only once cancellation can also report the process ID."""
        if self.recovery_label:
            print(
                f"{self.recovery_label} recovered id={self.record.id}", file=sys.stderr
            )


def start(
    client: Client,
    request: StartRequest,
    *,
    live: bool = False,
    timeout: float = DEFAULT_SUBMISSION_TIMEOUT,
    cancelled: Event | None = None,
) -> Submission:
    """Replay only an uncertain submission with the identical body."""
    stopped = cancelled or Event()
    ids = (
        f"request_id={request.request_id} "
        f"expected_instance_id={request.expected_instance_id}"
    )
    job = Backoff(f"{ids} submission")
    while True:
        try:
            # A late submission reply still resolves the outstanding request.
            record = client.processes.start(
                request,
                wait_seconds=None if live or job.ceiling else WAIT_SECONDS,
                include_output=not live,
            )
        except AgentError as exc:
            reason = f"HTTP {exc.status}: {exc.code}: {exc.message}"
            # A refusal cannot rule out execution of an earlier attempt.
            if not job.ceiling and (exc.status, exc.code) in _REFUSALS:
                raise SubmissionRefused(reason) from exc
            raise ValueError(reason) from exc
        except (TransportError, TLSError) as exc:
            # A reset can precede a TLS alert. Keep the cause visible, but
            # bound it because a malformed status line can contain peer data.
            reason = str(exc)
            if exc.__cause__ is not None:
                reason += f": {exc.__cause__!r:.512}"
            if not isinstance(exc, TransientTransportError):
                raise type(exc)(reason) from exc
            if stopped.is_set():
                raise
            now = monotonic()
            if not job.ceiling:
                print(f"{job.name} connection lost: {reason}", file=sys.stderr)
            elif job.ceiling == 1 and now < job.deadline:
                print(f"{job.name} backoff: {reason}", file=sys.stderr)
            job.lost(timeout, now)
            delay = min(job.retry, job.deadline) - monotonic()
            if stopped.wait(max(0, delay)):
                raise
            if monotonic() >= job.deadline:
                raise ValueError(f"submission recovery timeout: {reason}") from exc
        else:
            # Dot segments can change the path of a follow request.
            if record.id in (".", ".."):
                raise ValueError("invalid process ID")
            return Submission(record, job.name if job.ceiling else None)


def lookup(client: Client, request_id: str, pid: str, *, probe: bool) -> Process:
    """Confirm the request ID as well as the process ID checked by the client."""
    record = (
        client.processes.get(pid)
        if probe
        else client.processes.wait(pid, timeout_seconds=WAIT_SECONDS)
    )
    if record.request_id != request_id:
        raise ValueError("inconsistent process identity")
    return record


def wait(client: Client, request_id: str, pid: str, limit: float) -> Process:
    """Probe without a long wait during an outage so recovery can be confirmed."""
    job = CommandRecovery(f"request_id={request_id} id={pid} process")

    while True:
        record = job.run(
            limit, lambda: lookup(client, request_id, pid, probe=bool(job.ceiling))
        )
        job.progress()
        if record.state == "finished":
            return record


def final_output(client: Client, finished: Process, limit: float) -> Process:
    """Return matching final metadata, with prefixes when available."""
    job = CommandRecovery(f"request_id={finished.request_id} id={finished.id} output")
    try:
        record = job.run(
            limit, lambda: client.processes.get(finished.id, include_output=True)
        )
    except AgentError as exc:
        if (exc.status, exc.code) != (500, "internal"):
            raise
        # Either file can fail the combined read. Raw reads carry no identity,
        # so verify the record first, under the same outage deadline.
        job.check()
        print(f"{job.name}: {exc}, verifying before separate reads", file=sys.stderr)
        record = job.run(limit, lambda: client.processes.get(finished.id))
    if (
        record.request_id != finished.request_id
        or record.state != "finished"
        or record.outcome != finished.outcome
        or record.exit_code != finished.exit_code
    ):
        raise ValueError("inconsistent finished process")
    job.progress()
    return record


def summary(process: Process) -> dict[str, object]:
    """Keep the remote outcome separate from local retrieval failures."""
    fields = {
        "request_id": process.request_id,
        "id": process.id,
        "outcome": process.outcome,
        "exit_code": process.exit_code,
        "detail": process.detail,
        "interrupt_reason": process.interrupt_reason,
        "cleanup": process.cleanup,
    }
    return {key: value for key, value in fields.items() if value is not None}
