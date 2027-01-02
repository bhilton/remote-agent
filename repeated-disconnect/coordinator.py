"""Serial scheduling decisions for a single assigned attempt in the replay."""

from time import monotonic
from remote import ready_instance


class Parent:
    """Keep publication and health I/O outside this single-owner decision loop."""

    def __init__(self, attempt, deadline):
        self.attempt = attempt
        self.deadline = deadline
        self.decisions = {}
        self.pending = None
        self.sibling = False
        self.failures = []
        self.withdrawn = False

    def admit(self):
        """Reserve a sibling slot only while no transition owns the device."""
        if self.withdrawn or self.pending or self.sibling:
            return False
        self.sibling = True
        return True

    def grant(self, req):
        """Consume an ID even on denial and reserve before returning a marker."""
        key = req.transition_id.lower()
        if req.attempt_id != self.attempt or key in self.decisions:
            return None
        end = monotonic() + req.seconds
        if (
            self.withdrawn
            or req.kind not in ("sleep", "hibernate")
            or self.pending
            or self.sibling
            or end > self.deadline
        ):
            self.decisions[key] = None
            return None
        self.decisions[key] = end
        self.pending = req
        return req.transition_id + ".ack"

    def allowed(self):
        """Restore normal monitoring at expiry even while recovery is blocked."""
        return (
            self.pending is not None
            and monotonic() < self.decisions[self.pending.transition_id.lower()]
        )

    def missed(self, label):
        """Record the decision when a check misses its deadline, before callbacks."""
        if not self.allowed():
            # A miss outside any reservation needs separate device recovery.
            if self.pending is None:
                self.withdrawn = True
            self.failures.append(label)
            return False
        return True

    def recover(self, req, before, now, *, assigned, evidence, process):
        """Release only the matching sleep or hibernation on independent evidence."""
        if not (
            self.pending == req
            and assigned
            and evidence
            and process
            and req.kind in ("sleep", "hibernate")
            and before.boot_id
            and before.boot_id == now.boot_id
            and (before.os, before.arch, before.version)
            == (now.os, now.arch, now.version)
            and ready_instance(now, before.boot_mode, before.process_containment)
        ):
            return False
        self.pending = None
        return True
