# Two planned disconnects in one invocation

2027-01-02 UTC · Q100 · PROC-6, FILE-1, LOG-2, LOG-3

**Keep the decision history for the whole attempt, but allow only one
outstanding transition.** Verified recovery ends the allowance early.
Expiry restores ordinary monitoring even if recovery is still pending.
The parent must keep the device reserved until recovery is verified or
the device is withdrawn.

The [framework probe][probe] exercised this distinction with one process
per trial. All 12 workloads exited zero with confirmed cleanup. Nine
trials retained a health failure. The agent could report the process
outcome in every case. Only the framework knew which outages it had
authorized. The results support [ADR 0056](../adr/0056-expected-disconnects.md)
and leave the [one-decision example](../../examples/workload/disconnect.py)
unchanged.

## What happened

Each row covers three trials. The first transition always recovered early.
An unrelated outage, when present, followed verified recovery of the second
transition while the same workload was still running.

| Second recovery | Later outage | Health failures retained in each trial | Device decision in this probe |
| --- | --- | --- | --- |
| Early | No | None | Available |
| Early | Yes | Unrelated outage | Withdrawn |
| After expiry | No | Miss after expiry | Available after verification |
| After expiry | Yes | Both misses outside permission | Withdrawn |

The most revealing cases were the six unrelated outages. All occurred
before the first grant's original four seconds would have elapsed. Three
also fell inside the second grant's original two seconds. Checking only
the latest expiry time would have excused those three failures. Clearing
the active grant on verified return rejected all six. Withdrawal after an
unrelated miss was a conservative choice for this experiment. Each trial
started with a fresh simulated assignment.

## Ordering and controls

1. The [workload] wrote a sleep request with a unique ID in a fresh
   attempt directory. The [parent] reserved the device and recorded a
   monotonic expiry before publishing the empty acknowledgment marker.
   The probe discarded the successful write result above the client.
   The workload observed the marker within its own local wait and
   recorded one action. The parent retained the decision without retrying
   publication.
2. The host paused only the agent's main process over SSH. A real HTTPS
   inspection timed out during the allowance. The runner and workload
   continued. After resuming the agent the controller checked the
   assignment, environment, version, readiness, same boot, original
   running process and matching action record. Only then did the fixture
   request hibernation with a second ID.
3. Replaying the first request and presenting its recovery evidence
   during the second reservation could neither publish a marker nor
   release the device. Both IDs stayed consumed after release. Additional
   controls rejected sibling conflicts, replay of a denial, insufficient
   remaining task time and incomplete or inconsistent recovery evidence.
4. In six trials the agent remained paused across the second expiry.
   A scheduled check observed expiry 1.4–5.3 ms after the deadline,
   with an inspection still outstanding and sibling admission blocked.
   A separate inspection with a 200 ms timeout failed under ordinary
   monitoring. Resuming the agent let the delayed check finish. Fresh
   verification released the reservation and preserved the failure.

An unrelated synthetic progress callback stayed blocked on the example's
[delivery worker](../../examples/workload/callbacks.py) through both
decisions and process completion. The parent handled requests separately
and the controller checked expiry independently of the delayed inspection.
Neither grant reset the 30-second task budget. The harness released the
callback before joining it. This does not test terminating a stuck worker.

## Scope and replay

See the [replay instructions][source] and [12 traces][data]. A macOS
controller used the installed Python 3.14 wheel over mutual TLS to a
disposable Ubuntu 24.04 ARM64 VM with delegated cgroup v2. A per-guest
CA checked through SSH represented the external assignment. The measured
delays describe these trials only.

The action receipt and host pause simulated a transition. The probe
exercised real marker writes, timeouts and process lookups without
dropping packets or changing machine power. It cannot establish suspend
clock behavior (Q60). Reboot still requires [separate authorization](../workload-events.md#planned-disconnects)
for any continuation.

[source]: https://github.com/bhilton/remote-agent/tree/dfbedf4f032a980bffcb966d4cb27d8b40af1bf2/repeated-disconnect
[probe]: https://github.com/bhilton/remote-agent/blob/dfbedf4f032a980bffcb966d4cb27d8b40af1bf2/repeated-disconnect/probe.py
[parent]: https://github.com/bhilton/remote-agent/blob/dfbedf4f032a980bffcb966d4cb27d8b40af1bf2/repeated-disconnect/coordinator.py
[workload]: https://github.com/bhilton/remote-agent/blob/dfbedf4f032a980bffcb966d4cb27d8b40af1bf2/repeated-disconnect/workload.py
[data]: https://github.com/bhilton/remote-agent/blob/dfbedf4f032a980bffcb966d4cb27d8b40af1bf2/repeated-disconnect/results.jsonl
