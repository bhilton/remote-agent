# Cost of recording Linux command ownership (Q51.4b)

On 2026-12-22 UTC, publishing [ownership](../adr/0052-linux-cgroup-recovery.md)
before execution in the Q51.4b prototype took about 1 ms at the median
on a disposable Ubuntu ARM64 VM. The median of paired changes in
short-command latency was 1.26–1.53 ms. This includes publication. Do not
add these costs together. The runner's exit wakes waiting clients
before the agent reconciles ownership, so the client timing need
not include all cleanup work.

## Measurements

All times are milliseconds. Each account ran 800 measured commands per
build for the comparison and another 400 for the publication timer.

| Account | Baseline median / p95 | With ownership median / p95 | Median paired change | Publication median / p95 |
| --- | ---: | ---: | ---: | ---: |
| Ordinary | 2.76 / 3.65 | 4.39 / 6.57 | +1.53 | 1.00 / 1.75 |
| Root | 2.68 / 3.65 | 4.02 / 5.55 | +1.26 | 0.96 / 1.25 |

All eight pairs for each account were slower with ownership. Differences
between adjacent block medians ranged from +1.07 to +2.42 ms for the
ordinary user and +0.81 to +1.76 ms for root. A command that does almost
no work makes the cost conspicuous. The storage and virtualization
overhead on this machine may differ substantially from a test farm.
Use these results as local evidence for M4. Production targets remain open.

## Method

Only the baseline is pinned. Repeating the comparison requires
reconstructing the candidate, controller, timers and injected faults.
The bare `argv` body below was valid in these builds.

For new commands today, copy the inspected agent's `instance_id` from
`GET /v1/agent` into `expected_instance_id` at construction. Replay a
retained request with its original ID and body, even after restart
([ADR 0053](../adr/0053-serving-instance-identity.md)).

1. Build the baseline at `9448d49312b649bf270e507450c882d8b0131d07`
   and the Q51.4b agent with Go 1.27.5, `CGO_ENABLED=0 GOOS=linux
   GOARCH=arm64 go build -o <output> ./cmd/remote-agent`. Call these
   builds A and B. Use a disposable Lima plain-mode Ubuntu 24.04.5 guest
   with kernel 6.8.0-147-generic, systemd 255 and cgroup v2. Place state
   on guest ext4 under `/var/tmp` (mount option `commit=30`).
2. Run a Python 3.12 controller and its agent inside a transient
   service with `Delegate=yes`. Run the accounts separately. Start
   each block with a fresh state directory, explicit cgroup selection,
   expiry disabled and a private loopback mutual TLS connection.
   Verify the listener and containment readiness.
3. Alternate builds in four repetitions of A B B A. In each block,
   discard ten warm-ups. Time 100 sequential requests on the same
   connection with a monotonic clock. Measure from sending
   `POST /v1/processes?wait=finished` with
   `{"argv":["/usr/bin/true"]}` through reading the response body.
   Require HTTP 201, `exited` and code zero every time. Check for
   outstanding groups and ownership files before stopping the agent.
4. Pool requests by build for the median and nearest-rank p95.
   Pair adjacent blocks, subtract the A median from the B median
   within each pair, then take the median of those eight differences.
5. In a separate scratch build of B, time only the call to
   [Publish](../../internal/cgroup/owner_linux.go) with `time.Now`
   and `time.Since` in the runner. Write elapsed nanoseconds to the
   runner log after stopping the timer. Repeat four blocks with the
   same warm-ups. This includes identity validation, ownership file
   creation and sync, publication, pending marker and directory syncs.
   It excludes command creation and subsequent reclamation. Do not use
   the instrumented build in the paired comparison.

## Failure and lifecycle checks

In separate builds inject EIO in place of the temporary file sync,
first for initial publication, then for release. Both accounts observed
`start_failed` without the command marker in the first case. A replay
returned the original process. In the second, deletion returned 409
`cleanup_unconfirmed`, the managed record remained and replay succeeded.
Restarting the unmodified candidate completed release and allowed
deletion while the child was still running.

Kill a test runner while a command and its child occupy the managed
group. Deletion and one-second expiry both preserved the interrupted
process. In the same run, expiry removed the history of an intentionally
released group. After the abandoned helpers exited voluntarily, expiry
succeeded. Restart with process groups and age expiry disabled. Release
the remaining child and check that the empty group, its nested directory
and the independent ownership file disappear on the one-minute pass.
Both accounts passed. The Q51.4b agent did not signal abandoned work.

Under [ADR 0052](../adr/0052-linux-cgroup-recovery.md), recovery now
checks ownership and the records under the original runner lock before
signaling verified abandoned work. It leaves released children alone.
See the [recovery tests](../../acceptance/cgroup_recovery_linux_test.go)
and [retention test](../../acceptance/cgroup_linux_test.go).
