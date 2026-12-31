# Cost of reporting Linux cgroup cleanup (Q51.4d.1)

On 2026-12-22 UTC, the median paired change in time to receive a
finished command was −0.11 ms for an ordinary account and +0.12 ms
for root. Each measurement had pairs in both directions. The results
do not establish a consistent slowdown or speedup on this VM.
Representative hardware and production targets remain open in M4.

A controller can receive the outcome before cleanup is confirmed.
In the sequential series, 524 of 800 ordinary and 529 of 800 root
responses from the Q51.4d.1 prototype (B) reported `unconfirmed`
despite a successful exit.
Every command eventually had a `confirmed` marker. No command groups
or owners remained at the end of any block. A controller that needs
cleanup evidence must allow for a later observation.

Under [ADR 0052](../adr/0052-linux-cgroup-recovery.md), a verified
empty group permits new work while its marker is pending. Unsafe
history deletion returns 409 `cleanup_unconfirmed`. If abandoned work
might remain, [admission](2026-12-linux-cgroup-admission.md) returns
503 `cleanup_unconfirmed` for otherwise eligible new starts. See the
[recovery tests](../../acceptance/cgroup_recovery_linux_test.go).

## Measurements

Times in milliseconds are measured from submission. The two rows per
account come from separate runs, so subtracting them would not give
the time spent on cleanup.

| Account | End of measurement | A median / p95 | B median / p95 | Median paired change |
| --- | --- | ---: | ---: | ---: |
| Ordinary | Finished response | 3.97 / 6.75 | 3.83 / 6.02 | −0.11 |
| Root | Finished response | 3.82 / 4.88 | 3.94 / 5.31 | +0.12 |
| Ordinary | Owner removal observed | 3.86 / 5.48 | 3.87 / 5.67 | −0.05 |
| Root | Owner removal observed | 4.01 / 5.26 | 4.05 / 5.54 | −0.06 |

| Account | A median commands/s | B median commands/s | Median paired change |
| --- | ---: | ---: | ---: |
| Ordinary | 240.4 | 246.4 | +2.5% |
| Root | 249.0 | 242.5 | −3.8% |

## Marker operation

A separate instrumented run measured only the marker operation and its
process directory sync. Both builds already pay for that sync. A removes
the pending marker and B renames it to `cgroup.confirmed`.

| Account | A median / p95 (µs) | B median / p95 (µs) | Median paired change (µs) |
| --- | ---: | ---: | ---: |
| Ordinary | 260.9 / 397.5 | 258.9 / 420.2 | +8.8 |
| Root | 263.7 / 413.2 | 252.7 / 420.3 | −6.8 |

Paired changes ranged from −68.8 to +40.1 µs for the ordinary account
and from −64.0 to +58.6 µs for root. The timer excludes response
encoding and independent owner retirement. Do not add these figures
to end-to-end latency, which can overlap with marker publication.

## Method

Compare the parent revision `4a7ea8c823d28070ebc66820857a91075b7078fc`
(A) with the Q51.4d.1 prototype (B). B predates the final validation
of conflicting release records. The timed commands never use release.
Only A is pinned. Repeating the experiment requires reconstructing
the candidate, controller, timers and injected fault.
Build both with Go 1.27.5 and
`CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o <output> ./cmd/remote-agent`.
Use the [ownership experiment](2026-12-linux-cgroup-ownership.md)
environment on disposable Ubuntu 24.04.5 ARM64 with kernel 6.8.0-147,
systemd 255 and guest ext4 under `/var/tmp` (`commit=30`).

Run a Python 3.12 controller and the agent under each account in a
transient service with `Delegate=yes`. Set containment to `cgroup`,
disable expiry and verify startup readiness. Start each block with
fresh state and one loopback mutual TLS connection. Send sequential
`POST /v1/processes?wait=finished` requests for
`{"argv":["/usr/bin/true"]}`. Verify HTTP 201, `exited` and zero exit code.

That body is historical. For a new command today, set
`expected_instance_id` to the `instance_id` inspected on `GET /v1/agent`
when constructing the request. Repeat a retained request with its
original request ID and body across restarts
([ADR 0053](../adr/0053-serving-instance-identity.md)).

Run two separate series. In each, repeat A B B A four times, discarding
ten warm-ups and measuring 100 commands per block. That gives 800
samples per build, account and series. Use a monotonic clock.

1. Measure from submission through reading the response body. Compute
   throughput from the first submission to the last response in each
   measured block. Do no filesystem polling between these requests.
2. Measure from submission through the first observation after the
   response that the independent ownership record is gone. Check every
   50 microseconds. This includes response parsing and polling delay.
   The owner is removed after syncing the history marker. Its disappearance
   can precede the final sync of the ownership directory.

Pool times by build for the median and nearest-rank p95. Compute paired
changes by subtracting the A median from the B median for each adjacent
pair of blocks and taking the median of the eight differences. For
throughput use the median of the eight percentage changes.

After each block check that no outstanding owners, pending markers or
command groups remain. Check the confirmed marker in every B history
and retrieve the last command again to verify its disposition.

For the separate marker series, repeat the same block order and sample
counts with scratch builds. Use Go `time.Now` and `time.Since` around
removal and directory sync in A and around `commitMarker` in B.
After stopping the timer, write the process ID and elapsed nanoseconds
to stderr backed by tmpfs. Wait for owner retirement between commands.
Match the recorded IDs to the submission sequence before discarding
warm-ups and computing the same statistics.

## Failure checks

In a separate build, inject a directory sync error after the terminal
marker rename. For both dispositions and both accounts, verify the
independent record survives, deletion returns 409 `cleanup_unconfirmed`
and a repeat returns the same process. Restart without the fault.
Check that a released helper survives. Let it exit and verify that
`released` survives owner reclamation and a further restart.
