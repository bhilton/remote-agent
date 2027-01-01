"""Supervise one remote attempt on the controller's clock."""

from dataclasses import dataclass
from queue import Empty, Queue, SimpleQueue
from threading import Event, Thread
from time import monotonic

from callbacks import LiveWindow
from remote_agent import (
    Client,
    Process,
    RemoteAgentError,
    StartRequest,
    Stop,
    TransientTransportError,
    TransportError,
)


@dataclass(frozen=True)
class Observation:
    """Last process snapshot and any unresolved uncertainty about completion."""

    process: Process | None
    deadline_expired: bool
    error: str | None
    cleanup_until: float | None = None


def matches(request: StartRequest, process: Process) -> bool:
    """Check the request ID and the command fields used by the reference driver."""
    return (
        process.request_id == request.request_id
        and process.argv == request.argv
        and process.timeout_seconds == request.timeout_seconds
    )


def _recover_start(client: Client, request: StartRequest, until: float) -> Process:
    # An empty page can still have a continuation. Even a unique match on
    # the first page is insufficient if a later page repeats the ID.
    match = None
    after = None
    while monotonic() < until:
        page = client.processes.list(after=after)
        for process in page.processes:
            if process.request_id != request.request_id:
                continue
            if match is not None or not matches(request, process):
                raise RemoteAgentError("ambiguous submission")
            match = process
        after = page.next
        if after is None:
            if match is not None:
                return match
            break
    raise RemoteAgentError("submission not confirmed")


def supervise(
    client: Client,
    request: StartRequest,
    *,
    reconciliation_seconds: float,
    window: LiveWindow | None = None,
    recover_start: bool = False,
) -> Observation:
    """Submit once and allow a fixed interval after expiry to confirm completion."""
    if request.timeout_seconds is None:
        raise ValueError("execution timeout required")
    deadline = monotonic() + request.timeout_seconds
    cutoff = deadline + reconciliation_seconds
    replies: Queue[Process | RemoteAgentError | str] = Queue()
    done = Event()

    def submit() -> None:
        if monotonic() >= deadline:
            replies.put(RemoteAgentError("deadline expired before submission"))
            return
        try:
            replies.put(client.processes.start(request))
        except TransportError as exc:
            if not recover_start:
                replies.put(exc)
                return
            # History lookup can stall. Keep the original diagnostic even
            # when no final reply reaches the caller before the cutoff.
            replies.put(str(exc))
            try:
                replies.put(_recover_start(client, request, cutoff))
            except RemoteAgentError as failure:
                replies.put(RemoteAgentError(f"{exc} ({failure})"))
        except RemoteAgentError as exc:
            replies.put(exc)

    def stop(process_id: str) -> None:
        try:
            replies.put(client.processes.stop(process_id))
        except RemoteAgentError as exc:
            replies.put(exc)

    def observe(process_id: str, until: float) -> None:
        while not done.is_set() and monotonic() < until:
            try:
                snapshot = client.processes.wait(process_id)
            except RemoteAgentError as exc:
                replies.put(exc)
                # Only lookups by known ID are safe to repeat.
                done.wait(0.25)
                continue
            replies.put(snapshot)
            if snapshot.state == "finished":
                return

    # Inactivity timeouts cannot bound a whole call. Only the caller decides
    # what to retain, so blocked workers can safely outlive this attempt.
    process = None
    error = None
    try:
        if window is not None:
            window.open(deadline)
        Thread(target=submit, daemon=True).start()
        for expired, until in ((False, deadline), (True, cutoff)):
            if expired and window is not None:
                # Reconciliation can recover a process, never a live grant.
                window.close()
            observing = False
            while True:
                # A delayed wakeup can exhaust both budgets. Still request
                # a stop once, even when no time remains to observe it.
                if expired and process is not None and not observing:
                    Thread(target=stop, args=(process.id,), daemon=True).start()
                remaining = until - monotonic()
                if remaining <= 0:
                    break
                if process is not None and not observing:
                    Thread(
                        target=observe, args=(process.id, until), daemon=True
                    ).start()
                    observing = True
                    continue
                try:
                    reply = replies.get(timeout=remaining)
                except Empty:
                    break
                if isinstance(reply, str):
                    error = reply
                elif isinstance(reply, RemoteAgentError):
                    error = str(reply)
                    if process is None:
                        return Observation(None, monotonic() >= deadline, error)
                else:
                    process = reply
                    if process.state == "finished":
                        now = monotonic()
                        # Closing a live observer must not restart reconciliation.
                        cleanup_until = (
                            min(now, deadline) + reconciliation_seconds
                            if process.cleanup == "unconfirmed"
                            else None
                        )
                        return Observation(
                            process, now >= deadline, None, cleanup_until
                        )
        return Observation(process, True, error or "completion unknown")
    finally:
        if window is not None:
            window.close()
        done.set()


@dataclass(frozen=True)
class Cleanup:
    """Keep the effective cleanup status and first observed stop independently."""

    status: str | None
    observed_stop: Stop | None


def recheck_cleanup(
    client: Client, request: StartRequest, first: Process, until: float
) -> Cleanup:
    """Retain timely stop observations even when cleanup cannot be confirmed."""
    result = Cleanup(first.cleanup, first.stop)
    if not matches(request, first) or monotonic() >= until:
        return result
    replies: SimpleQueue[Process | None] = SimpleQueue()
    done = Event()

    def read() -> None:
        need_stop = first.stop is None
        while not done.is_set() and monotonic() < until:
            try:
                current = client.processes.get(first.id)
            except TransientTransportError:
                pass
            except RemoteAgentError:
                break
            else:
                # A recycled ID cannot establish either cleanup or a stop.
                if (
                    current.id != first.id
                    or not matches(request, current)
                    or current.state != "finished"
                    or current.outcome != first.outcome
                    or current.exit_code != first.exit_code
                ):
                    break
                if current.cleanup in ("confirmed", "released"):
                    replies.put(current)
                    return
                if current.cleanup != "unconfirmed":
                    break
                # The next GET can block past expiry or omit this stop.
                if need_stop and current.stop is not None:
                    replies.put(current)
                    need_stop = False
            done.wait(0.1)
        replies.put(None)

    # A blocked GET may outlive the budget. Only the caller accepts replies.
    Thread(target=read, daemon=True).start()
    try:
        while True:
            current = replies.get(timeout=max(0, until - monotonic()))
            if current is None or monotonic() >= until:
                return result
            result = Cleanup(current.cleanup, result.observed_stop or current.stop)
            if current.cleanup != "unconfirmed":
                return result
    except Empty:
        return result
    finally:
        done.set()
