"""Check ordered delivery and the marker decision at callback time."""

from dataclasses import replace
from threading import Event, current_thread
from time import monotonic

from callbacks import CallbackResult, Delivery, LiveWindow
from framework import Progress, WorkloadEvent

LIVE = WorkloadEvent("fixture", 2, Progress(3, 3), "live")


def test_delivery() -> None:
    """One worker drains both phases before the caller gets the result."""
    events = [LIVE, replace(LIVE, sequence=3, phase="final")]
    seen: list[WorkloadEvent] = []
    threads = set()

    def callback(event: WorkloadEvent) -> None:
        threads.add(current_thread())
        seen.append(event)

    delivery = Delivery(callback)
    for event in events:
        delivery.offer(event)
    assert delivery.finish() == CallbackResult(True, 3, None)
    assert seen == events
    assert len(threads) == 1 and current_thread() not in threads


def test_callback_failure() -> None:
    """Never replay an ambiguous side effect or deliver later events."""
    seen: list[int] = []

    def callback(event: WorkloadEvent) -> None:
        seen.append(event.sequence)
        if event.sequence == 2:
            raise RuntimeError("after write")

    delivery = Delivery(callback)
    for number in range(1, 5):
        delivery.offer(replace(LIVE, sequence=number))
    result = delivery.finish()
    assert seen == [1, 2]
    assert not result.complete and result.last_delivered_sequence == 1
    assert result.error and "after write" in result.error


def test_overflow() -> None:
    """Overflow drops pending events but credits an in-flight success."""
    entered, release = Event(), Event()
    seen: list[int] = []

    def callback(event: WorkloadEvent) -> None:
        seen.append(event.sequence)
        entered.set()
        assert release.wait(5)

    delivery = Delivery(callback)
    delivery.offer(LIVE)
    try:
        assert entered.wait(5)
        for number in range(3, 20):
            delivery.offer(replace(LIVE, sequence=number))
    finally:
        release.set()
        result = delivery.finish()
    assert seen == [2]
    assert not result.complete and result.last_delivered_sequence == 2
    assert result.error and "full" in result.error


def test_marker() -> None:
    """Only a matching live event can consume the one pending marker."""
    window = LiveWindow(LIVE.attempt_id)
    assert window.claim_until(LIVE, 1) is None
    window.open(monotonic() + 60)
    assert window.claim_until(replace(LIVE, attempt_id="other"), 1) is None
    assert window.claim_until(replace(LIVE, phase="final"), 1) is None
    assert window.claim_until(LIVE, 0) is None
    assert window.claim_until(LIVE, 1) is not None
    assert window.claim_until(LIVE, 1) is None
    assert window.claim_until(replace(LIVE, sequence=3), 1) is None


def test_stale_marker() -> None:
    """A delayed callback cannot authorize a write after expiry or closure."""
    expired = LiveWindow(LIVE.attempt_id)
    expired.open(monotonic())
    assert expired.claim_until(LIVE, 1) is None
    closed = LiveWindow(LIVE.attempt_id)
    closed.open(monotonic() + 60)
    closed.close()
    assert closed.closed.is_set()
    assert closed.claim_until(LIVE, 1) is None
    closed.open(monotonic() + 60)
    assert closed.claim_until(LIVE, 1) is None


def test_worker_exit() -> None:
    """An exception with a broken message must still fail delivery."""

    class Failure(BaseException):
        def __str__(self) -> str:
            raise ValueError("cannot format")

        def __getattribute__(self, name: str) -> object:
            if name == "__cause__":
                raise RuntimeError("cannot inspect cause")
            return super().__getattribute__(name)

    def callback(event: WorkloadEvent) -> None:
        raise Failure

    delivery = Delivery(callback)
    delivery.offer(LIVE)
    result = delivery.finish()
    assert not result.complete and result.last_delivered_sequence is None
    assert result.error and "Failure" in result.error
