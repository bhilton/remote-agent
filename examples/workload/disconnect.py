"""Simulate a parent's decision for one attempt on a shared device."""

import ntpath
import re
from collections.abc import Callable
from dataclasses import dataclass
from threading import Lock
from time import monotonic

from callbacks import LiveWindow
from framework import WorkloadEvent
from remote import ready_instance
from remote_agent import AgentInfo


@dataclass(frozen=True)
class Transition:
    """An explicit request, separate from the event that times its delivery."""

    attempt_id: str
    transition_id: str
    kind: str
    seconds: int

    def __post_init__(self) -> None:
        # The marker must also be an ordinary file on Windows (e.g. never NUL.ack).
        if not re.fullmatch(
            "[a-zA-Z0-9_-]{1,64}", self.transition_id
        ) or ntpath.isreserved(self.transition_id):
            raise ValueError("invalid transition ID")
        if self.kind not in ("sleep", "hibernate", "reboot"):
            raise ValueError("unknown transition kind")
        if type(self.seconds) is not int or self.seconds <= 0:
            raise ValueError("invalid outage duration")


class Device:
    """Keep the parent's reservation independent of worker lifetime."""

    def __init__(self, owner: str) -> None:
        self._lock = Lock()
        self._owner = owner
        self._active = {owner}
        self._decided = False
        self._reservation: Transition | None = None
        self._expiry = 0.0

    def admit(self, attempt: str) -> bool:
        """Check for a reservation while registering a sibling."""
        with self._lock:
            if self._reservation or attempt in self._active:
                return False
            self._active.add(attempt)
            return True

    def finish(self, attempt: str) -> None:
        """Retire a worker without assuming its marker write failed."""
        with self._lock:
            self._active.remove(attempt)

    @property
    def reserved(self) -> bool:
        """Whether recovery still blocks new work."""
        with self._lock:
            return self._reservation is not None

    @property
    def outage_allowed(self) -> bool:
        """Excuse a missed health observation only during the fixed interval."""
        with self._lock:
            return self._reservation is not None and monotonic() < self._expiry

    def grant(
        self,
        request: Transition,
        event: WorkloadEvent,
        window: LiveWindow,
        publish: Callable[[str], None],
        *,
        coordinated: bool = True,
    ) -> bool:
        """Decide once. A publication exception leaves the grant outstanding."""
        with self._lock:
            if self._decided or request.attempt_id != self._owner:
                return False
            # Even a denial is final. Never queue it behind a sibling.
            self._decided = True
            if (
                not coordinated
                or self._active != {self._owner}
                or event.attempt_id != self._owner
            ):
                return False
            expiry = window.claim_until(event, request.seconds)
            if expiry is None:
                return False
            self._reservation = request
            self._expiry = expiry
        publish(f"{request.transition_id}.ack")
        return True

    def recover(
        self,
        request: Transition,
        before: AgentInfo,
        current: AgentInfo,
        *,
        assignment_verified: bool,
        transition_verified: bool,
        process_verified: bool,
    ) -> bool:
        """Release only on matching evidence, independent of the task verdict."""
        with self._lock:
            boot_changed = before.boot_id != current.boot_id
            expects_reboot = request.kind == "reboot"
            if (
                self._reservation != request
                or not assignment_verified
                or not transition_verified
                or not process_verified
                or current.os != before.os
                or current.arch != before.arch
                or current.version != before.version
                or ready_instance(current, before.boot_mode, before.process_containment)
                is None
                or not before.boot_id
                or not current.boot_id
                or boot_changed != expects_reboot
            ):
                return False
            self._reservation = None
            return True
