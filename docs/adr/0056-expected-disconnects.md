# 0056. Authorize a planned disconnect before it starts

- **Status:** accepted
- **Date:** 2026-12-29

## Context

Each task monitors the assigned device through its controller. A parent
process coordinates tasks on that device. A workload can decide during a
test to suspend, hibernate or reboot. Its last event may still be on the
device when the controller decides that the device has failed. Flushing the
event before the transition cannot establish that anyone received it.

## Decision

Keep ordinary reporting and subprocess execution asynchronous (ADR 0054).
For a deliberate loss of connectivity in a supervised run, require an
explicit grant from the framework. The agent and Python client transport
events and files without interpreting them (LOG-2, LOG-3, FILE-1).

1. The workload requests one transition with its kind, a unique ID within
   the attempt and a maximum outage duration. It waits for a matching
   acknowledgment before acting. Use a local deadline because the clocks
   can differ. Denial or expiry fails the operation. Ignore late markers
   and never reuse an ID.
2. The parent checks for conflicting tasks and an outstanding transition
   while reserving the device against new work in the same scheduling
   decision. Deny by default if siblings are active, coordination is
   uncertain or the requested window cannot fit within the task budget.
   Do not queue requests.
3. The task controller registers the expected outage with its health
   monitor **before** publishing the grant. Publish an empty
   [marker](../workload-events.md#planned-disconnects) for that attempt
   and validated transition ID. The workload polls locally. Only the
   matching pending request can act on that marker, once. Replayed
   events cannot renew the window.
4. Bound the window on the controller clock, including time spent
   delivering the grant. Keep the overall task deadline running (PROC-6).
   A lost upload reply can mean the marker is already visible. Preserve
   the reservation and reconcile the same transition. Never infer denial
   from a transport failure or grant a stale request during final drain.

The parent retains responsibility if the worker disappears. Restore
ordinary monitoring on verified return or at expiry, whichever comes
first. Keep new work blocked until recovery is verified or the device
is withdrawn from use. A grant permits a gap in health observations.
It cannot turn an unrelated error into success.

### Recovery

Verify the original assignment independently, then inspect the environment,
version and readiness before admitting more work (ADRs 0053 and 0054).
A reconnected socket or agent instance ID cannot identify a power transition.

- After sleep or hibernation, expect the same boot identity and reconcile
  the original process by ID even if the agent restarted (REL-4). Require
  workload or platform evidence of the transition. An unchanged boot ID
  alone cannot distinguish sleep from network loss.
- After reboot, require a different boot identity. Reconcile the original
  process record and preserve its recorded outcome. Start any continuation
  explicitly as new work bound to the newly inspected instance (ADRs 0003
  and 0023).

Missing or contradictory evidence leaves recovery unverified. Apply the
framework's recovery policy if the expected return cannot be established.

### Demonstration (Q87.5a.2c)

The [example coordinator](../../examples/workload/disconnect.py) makes
one decision per attempt. A replay after a sibling finishes cannot turn
a denial into a grant. Keep network I/O outside the scheduling decision.
A marker already in flight cannot be revoked. Match recovery to the
reserved attempt and transition so stale evidence cannot release a
newer reservation. A recovered device can still have a failed task.

The [installed-wheel fixture](../workload-events.md#what-the-example-tests)
supplies a separate request during a live progress callback. Progress
alone carries no authority to disconnect. The marker write, inspection
and process lookup are real. The outage and transition evidence are
simulated, so the example cannot establish power or clock behavior
during suspension.

## Alternatives considered

- A one-way notification races the device going offline.
- A test-wide exemption could conceal an unrelated failure. A static
  scheduling flag duplicates existing task selection and cannot identify
  the moment to change monitoring.
- A dedicated reverse channel adds connection and recovery state. Rare
  transitions can afford polling an atomically published marker.

## Consequences

The framework owns coordination across workers. No scheduler, workload
SDK or transition endpoint is required in this repository. The local
example remains usable without a controller. This decision leaves the
agent's treatment of suspended time open under Q60.
