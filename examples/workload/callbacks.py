"""Deliver validated workload events independently of supervision."""

from collections.abc import Callable
from dataclasses import dataclass
from queue import Full, Queue, ShutDown
from threading import Event, Lock, Thread
from time import monotonic

from framework import WorkloadEvent


@dataclass(frozen=True)
class CallbackResult:
    """Delivery of offered events, independent of evidence completeness."""

    complete: bool
    last_delivered_sequence: int | None
    error: str | None


class Delivery:
    """Offer events from one collector to one ordered callback worker."""

    def __init__(self, on_event: Callable[[WorkloadEvent], None]) -> None:
        # Even the largest valid attempt fits (eight progress events plus seven).
        self._pending = Queue[WorkloadEvent](maxsize=16)
        self._last: int | None = None
        self._error: str | None = None
        self._worker = Thread(target=self._deliver, args=(on_event,))
        self._worker.start()

    def offer(self, event: WorkloadEvent) -> None:
        """Keep collecting evidence even when delivery stalls or fails."""
        try:
            self._pending.put_nowait(event)
        except Full:
            self._error = "callback queue full"
            self._pending.shutdown(immediate=True)
        except ShutDown:
            pass

    def _deliver(self, on_event: Callable[[WorkloadEvent], None]) -> None:
        while True:
            try:
                event = self._pending.get()
            except ShutDown:
                return
            try:
                on_event(event)
            except BaseException as exc:
                # Even a worker exit can follow a side effect. Never retry.
                self._pending.shutdown(immediate=True)
                # Record failure before inspecting a user exception. Even
                # formatting it can raise and leave a false success.
                self._error = "callback failed"
                try:
                    self._error = type(exc).__name__
                    self._error = f"{self._error}: {exc}"
                except BaseException:
                    pass
                return
            self._last = event.sequence

    def finish(self) -> CallbackResult:
        """Drain delivery before the caller can close its client."""
        self._pending.shutdown()
        self._worker.join()
        return CallbackResult(self._error is None, self._last, self._error)


class LiveWindow:
    """Guard one marker claim during supervision of a single attempt."""

    def __init__(self, attempt_id: str) -> None:
        self.closed = Event()
        self._lock = Lock()
        self._attempt_id = attempt_id
        self._deadline: float | None = None
        self._claimed = False

    def open(self, deadline: float) -> None:
        """Set the absolute monotonic deadline once."""
        with self._lock:
            if self._deadline is None and not self.closed.is_set():
                self._deadline = deadline

    def close(self) -> None:
        """Permanently refuse new claims without waiting for marker I/O."""
        with self._lock:
            self.closed.set()

    def claim_until(self, event: WorkloadEvent, seconds: int) -> float | None:
        """Return an absolute expiry only if the entire allowance fits."""
        with self._lock:
            if (
                event.phase != "live"
                or event.attempt_id != self._attempt_id
                or self._claimed
                or self.closed.is_set()
                or self._deadline is None
            ):
                return None
            now = monotonic()
            if not 0 < seconds <= self._deadline - now:
                return None
            self._claimed = True
            return now + seconds
