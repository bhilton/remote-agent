"""Exercise the parent decision and simulated workload without power changes."""

from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass, replace
from threading import Event
from unittest.mock import Mock

import pytest

import callbacks
import disconnect
from callbacks import Delivery, LiveWindow
from disconnect import Device, Transition
from framework import Progress, WorkloadEvent
from remote_agent import AgentInfo

LIVE = WorkloadEvent("fixture", 2, Progress(3, 3), "live")
REQUEST = Transition("fixture", "transition-003", "hibernate", 10)
INFO = AgentInfo(
    version="1",
    os="linux",
    arch="arm64",
    boot_mode="normal",
    boot_id="boot",
    process_containment="cgroup",
    instance_id="original",
    request_index_complete=True,
    process_containment_available=True,
    process_cleanup_ready=True,
)


@pytest.fixture
def clock(monkeypatch: pytest.MonkeyPatch) -> Mock:
    """Advance the controller clock independently of the workload."""
    now = Mock(return_value=100)
    monkeypatch.setattr(callbacks, "monotonic", now)
    monkeypatch.setattr(disconnect, "monotonic", now)
    return now


@pytest.fixture
def window(clock: Mock) -> LiveWindow:
    """Leave exactly enough execution time for the requested outage."""
    live = LiveWindow("fixture")
    live.open(110)
    return live


@pytest.mark.parametrize("name", ["", "../ack", "x\\y", "NUL", "x:y", "é", "a" * 65])
def test_marker_id(name: str) -> None:
    """The grant can only name an ordinary basename on either OS."""
    with pytest.raises(ValueError):
        replace(REQUEST, transition_id=name)


@pytest.mark.parametrize("seconds", [0, -1, True, 0.5])
def test_duration(seconds: int) -> None:
    """Require positive whole seconds."""
    with pytest.raises(ValueError):
        replace(REQUEST, seconds=seconds)


def test_kind() -> None:
    """Unknown transitions have no boot policy."""
    with pytest.raises(ValueError):
        replace(REQUEST, kind="shutdown")


def test_conflict(window: LiveWindow) -> None:
    """Clearing a conflict cannot resurrect a denied request."""
    device = Device("fixture")
    publish = Mock()
    assert device.admit("sibling")
    assert not device.grant(REQUEST, LIVE, window, publish)
    device.finish("sibling")
    assert not device.grant(REQUEST, LIVE, window, publish)
    assert not device.reserved and not device.outage_allowed
    publish.assert_not_called()


def test_uncertain(window: LiveWindow) -> None:
    """Deny when the parent cannot establish exclusive ownership."""
    device = Device("fixture")
    publish = Mock()
    assert not device.grant(REQUEST, LIVE, window, publish, coordinated=False)
    assert not device.grant(REQUEST, LIVE, window, publish)
    publish.assert_not_called()


@pytest.mark.parametrize(
    "reason", ["final", "closed", "event", "owner", "window", "budget"]
)
def test_ineligible(reason: str, window: LiveWindow, clock: Mock) -> None:
    """Require matching live supervision and sufficient remaining budget."""
    device = Device("fixture")
    publish = Mock()
    event, request = LIVE, REQUEST
    match reason:
        case "final":
            event = replace(LIVE, phase="final")
        case "closed":
            window.close()
        case "event":
            event = replace(LIVE, attempt_id="other")
        case "owner":
            request = replace(REQUEST, attempt_id="other")
        case "window":
            window = LiveWindow("other")
            window.open(110)
        case "budget":
            clock.return_value += 0.01
    assert not device.grant(request, event, window, publish)
    assert not device.reserved and not device.outage_allowed
    publish.assert_not_called()


@dataclass
class _Wait:
    deadline: int
    pending: bool = True

    def observe(self, marker: str, now: int) -> bool:
        if now >= self.deadline:
            self.pending = False
        if not self.pending or marker != "transition-003.ack":
            return False
        self.pending = False
        return True


def test_ambiguous(window: LiveWindow, clock: Mock) -> None:
    """After a lost reply or worker exit the parent still owns the decision."""
    device = Device("fixture")
    markers: list[str] = []

    def publish(name: str) -> None:
        markers.append(name)
        raise ConnectionError("lost reply")

    def deliver(event: WorkloadEvent) -> None:
        device.grant(REQUEST, event, window, publish)

    worker = Delivery(deliver)
    worker.offer(LIVE)
    result = worker.finish()
    wait = _Wait(5)
    assert not wait.observe("other.ack", 1)
    assert wait.observe(markers[0], 2)
    assert not wait.observe(markers[0], 3)
    clock.return_value = 109
    assert device.outage_allowed
    replay = LiveWindow("fixture")
    replay.open(200)
    assert not device.grant(REQUEST, LIVE, replay, publish)
    assert markers == ["transition-003.ack"]
    device.finish("fixture")
    clock.return_value = 110
    assert not device.outage_allowed and device.reserved
    assert not device.admit("sibling")
    assert _recover(device)
    assert device.admit("sibling")
    assert not result.complete and result.error == "ConnectionError: lost reply"


def test_blocked(window: LiveWindow, clock: Mock) -> None:
    """An in-flight write cannot block admission checks or extend either deadline."""
    device = Device("fixture")
    entered, release = Event(), Event()
    wait = _Wait(5)

    def publish(name: str) -> None:
        entered.set()
        assert release.wait(5)
        assert not wait.observe(name, 5)

    with ThreadPoolExecutor(max_workers=1) as pool:
        result = pool.submit(device.grant, REQUEST, LIVE, window, publish)
        try:
            assert entered.wait(5)
            clock.assert_called_once()
            assert device.outage_allowed and not device.admit("other")
            clock.return_value = 110
            window.close()
            assert not device.outage_allowed and not device.admit("other")
        finally:
            release.set()
        assert result.result()
    assert device.reserved and not device.outage_allowed


def _recover(
    device: Device, request: Transition = REQUEST, current: AgentInfo = INFO
) -> bool:
    return device.recover(
        request,
        INFO,
        current,
        assignment_verified=True,
        process_verified=True,
        transition_verified=True,
    )


@pytest.mark.parametrize("kind", ["sleep", "hibernate", "reboot"])
def test_recovery(kind: str, window: LiveWindow) -> None:
    """Require the expected boot change independently of an agent restart."""
    request = replace(REQUEST, kind=kind)
    device = Device("fixture")
    assert device.grant(request, LIVE, window, Mock())
    current = replace(INFO, instance_id="replacement")
    rebooted = replace(current, boot_id="next")
    expected, wrong = (rebooted, current) if kind == "reboot" else (current, rebooted)
    assert not _recover(device, request, wrong)
    assert not _recover(device, request, replace(expected, boot_id=None))
    assert not _recover(device, replace(request, attempt_id="old"), expected)
    assert not _recover(device, replace(request, transition_id="old"), expected)
    assert device.reserved and device.outage_allowed
    assert _recover(device, request, expected)
    assert not device.reserved and not device.outage_allowed
    replay = LiveWindow("fixture")
    replay.open(200)
    publish = Mock()
    assert not device.grant(request, LIVE, replay, publish)
    publish.assert_not_called()
    assert device.admit("next")
    assert not _recover(device, request, expected)


@pytest.mark.parametrize("missing", ["assignment", "transition", "process"])
def test_missing_evidence(missing: str, window: LiveWindow) -> None:
    """An inspection alone cannot demonstrate return."""
    device = Device("fixture")
    assert device.grant(REQUEST, LIVE, window, Mock())
    assert not device.recover(
        REQUEST,
        INFO,
        INFO,
        assignment_verified=missing != "assignment",
        transition_verified=missing != "transition",
        process_verified=missing != "process",
    )
    assert device.reserved


@pytest.mark.parametrize(
    "current",
    [
        replace(INFO, os="windows"),
        replace(INFO, arch="amd64"),
        replace(INFO, version="2"),
        replace(INFO, boot_mode="safe"),
        replace(INFO, process_containment="group"),
        replace(INFO, boot_id=""),
        replace(INFO, instance_id=None),
        replace(INFO, request_index_complete=None),
        replace(INFO, process_cleanup_ready=False),
        replace(INFO, process_containment_available=False),
    ],
)
def test_unverified(current: AgentInfo, window: LiveWindow) -> None:
    """A changed environment or uncertain readiness keeps the reservation."""
    device = Device("fixture")
    assert device.grant(REQUEST, LIVE, window, Mock())
    assert not _recover(device, REQUEST, current)
    assert not device.admit("next")
