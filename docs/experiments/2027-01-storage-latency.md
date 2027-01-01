# Command control under storage pressure

2027-01-01 UTC · PERF-1, PROC-2, PROC-5, CONN-4, FILE-1

**All 900 measured commands reached a verified stopped outcome.**
Under pressure, the slowest host's 95th percentile was 95 ms for stop
acknowledgement, 349 ms for observed exit and 399 ms for the final
record. An independent upload waiting for more input did not prevent
control on any host. These hosted observations cannot establish
production bounds or [M4 targets](../adr/0044-performance-measurements.md).

## Results

All values are milliseconds. Each cell shows **p50 / p95 / p99 / max**
for 100 observations. Idle adds no writers. Pressure adds eight durable
writers. Blocked adds a stalled upload to that load. Marker measures
when the controller first observed the helper's PID. Read measures
the successful running status GET.

### Submission and running status

| Host | Condition | Submit | Marker | Read |
| --- | --- | ---: | ---: | ---: |
| Ubuntu 24.04 | Idle | 1.59 / 2.22 / 3.45 / 3.46 | 7.37 / 8.76 / 9.57 / 9.81 | 0.38 / 0.46 / 0.57 / 1.19 |
| Ubuntu 24.04 | Pressure | 3.38 / 5.38 / 8.54 / 18.29 | 14.12 / 19.01 / 28.09 / 30.08 | 0.98 / 2.23 / 3.12 / 15.69 |
| Ubuntu 24.04 | Blocked | 3.36 / 5.37 / 7.11 / 24.75 | 13.75 / 18.43 / 27.50 / 30.67 | 0.84 / 2.66 / 3.59 / 5.32 |
| Windows 2022 | Idle | 3.83 / 9.33 / 17.73 / 18.85 | 38.13 / 46.19 / 53.80 / 70.43 | 0.79 / 1.59 / 2.51 / 2.97 |
| Windows 2022 | Pressure | 9.79 / 52.96 / 57.71 / 59.80 | 59.32 / 94.07 / 101.89 / 105.37 | 2.83 / 43.38 / 51.87 / 53.56 |
| Windows 2022 | Blocked | 6.86 / 49.89 / 58.27 / 60.16 | 57.68 / 95.48 / 100.93 / 125.72 | 2.04 / 37.86 / 47.01 / 47.08 |
| Windows 2025 | Idle | 3.60 / 4.41 / 6.12 / 105.47 | 29.92 / 31.40 / 32.78 / 131.85 | 0.56 / 0.62 / 0.68 / 0.71 |
| Windows 2025 | Pressure | 19.08 / 48.77 / 58.83 / 59.30 | 53.14 / 88.18 / 94.50 / 103.79 | 5.81 / 25.53 / 40.54 / 45.89 |
| Windows 2025 | Blocked | 29.35 / 58.03 / 59.90 / 88.59 | 61.66 / 93.33 / 118.66 / 131.69 | 9.89 / 32.64 / 48.14 / 51.29 |

### Stopping a command

| Host | Condition | Stop | Exit | Final |
| --- | --- | ---: | ---: | ---: |
| Ubuntu 24.04 | Idle | 0.93 / 1.16 / 2.31 / 17.10 | 249.71 / 250.49 / 251.05 / 251.66 | 271.28 / 272.04 / 272.82 / 273.38 |
| Ubuntu 24.04 | Pressure | 1.91 / 4.03 / 15.60 / 18.48 | 248.32 / 252.62 / 261.95 / 267.50 | 271.52 / 278.35 / 289.65 / 290.54 |
| Ubuntu 24.04 | Blocked | 2.04 / 3.14 / 3.80 / 3.92 | 248.34 / 250.70 / 255.09 / 260.50 | 271.41 / 278.68 / 280.73 / 283.58 |
| Windows 2022 | Idle | 5.39 / 11.70 / 16.60 / 36.78 | 245.40 / 252.76 / 265.54 / 295.65 | 249.52 / 261.61 / 284.11 / 300.78 |
| Windows 2022 | Pressure | 47.38 / 94.99 / 151.84 / 166.19 | 305.09 / 349.03 / 361.21 / 377.29 | 342.02 / 398.94 / 428.66 / 463.67 |
| Windows 2022 | Blocked | 35.88 / 80.06 / 96.15 / 103.86 | 298.67 / 334.54 / 348.33 / 349.27 | 306.44 / 395.17 / 401.13 / 446.09 |
| Windows 2025 | Idle | 1.40 / 1.65 / 1.90 / 1.91 | 245.52 / 246.26 / 246.30 / 246.41 | 249.38 / 250.26 / 250.89 / 251.33 |
| Windows 2025 | Pressure | 22.08 / 63.83 / 84.40 / 89.75 | 283.17 / 316.46 / 331.25 / 347.57 | 308.80 / 349.32 / 355.37 / 378.96 |
| Windows 2025 | Blocked | 33.62 / 66.41 / 85.75 / 97.13 | 284.81 / 315.00 / 330.11 / 330.66 | 312.91 / 357.57 / 368.22 / 380.03 |

### Interpretation

- Storage pressure affected Windows control calls much more than
  Ubuntu in this sample. For example, Windows Server 2022 stop
  acknowledgement rose from 11.70 to 94.99 ms at p95. Even the
  successful running GET went from 1.59 to 43.38 ms.
- The helper waited on a gate with a 90-second timeout. We asked for
  a stop as soon as we confirmed it was running. This tends to place the stop early in the
  [runner's 250 ms polling cycle](../../internal/runner/supervise.go).
  Idle median exit times near 250 ms are consistent with that timing.
  They are not estimates for stops issued at random points in long jobs.
- The stalled upload did not consistently increase latency. Eight writers ran
  continuously, so the I/O rate varied. Approximate
  median completed writes per second across the six blocks for pressure
  and blocked respectively were 5,270 and 5,263 on Ubuntu, 352 and 383
  on Windows Server 2022, and 561 and 543 on Windows Server 2025.
  Differences between conditions cannot be attributed to the upload alone.
- Keep separate budgets for acknowledgement and confirmed termination.
  These observations give no reason to change the retry policy or add
  a lock. Before setting targets, repeat on representative storage with
  normal scanning and containment, including Windows 10 and Ubuntu ARM64.
  Exercise concurrent stops separately if the framework depends on an
  upper bound when another stop is blocked.

## Method

The [workflow] built the agent and [test command](../../acceptance/testprog/main.go)
at `7f3d855` with Go 1.27.5 and cgo disabled. Their sources were unchanged
from `2ebabce`. The [controller] used the
public Go client over loopback mutual TLS with a reusable connection
pool and an inspected instance ID. Windows used jobs. On Ubuntu the
fixture explicitly selected process groups. This trial does not measure
cgroup admission or cleanup.

The two Windows Server VMs reported Xeon Platinum 8573C CPUs and
NTFS. Ubuntu reported EPYC 7763 and an ext-family filesystem.
Backing storage, other tenants and scanning activity were unknown.
Each hosted x86-64 machine ran one agent. We warmed up with five commands
per condition, then used each of the six possible condition orders once.
Blocks contained 17, 17, 16, 17, 17 and 16 observations per condition.
The controller ran one command at a time and removed each finished
record outside the timed intervals.

- **Idle** had no added writers.
- **Pressure** ran eight independent [writers] on the same filesystem
  outside agent state. Each repeatedly staged, flushed, closed and
  replaced its own 4 KiB file using the durable state writer. Every
  writer completed a write before the block and made progress during it.
  These goroutines ran in the controller, so measurements also include
  scheduling contention there.
- **Blocked** added an upload on a separate client to the pressure
  condition. The controller withheld EOF after 64 KiB. It checked the
  staged file size before the block and again before releasing EOF,
  then checked creation, size, digest, final bytes and cleanup.

The upload held a handler waiting for input. It did not hold the stop
mutex or block a rename. This tests independent control during a stalled
transfer. It cannot bound the delay behind another stop whose own
publication stalls.

## Intervals

All intervals use the controller's monotonic clock, with the performance
counter on Windows. The server and target clocks need not agree.

| Metric | Start and end |
| --- | --- |
| Submit | Start request through decoded creation response, without waiting for exit. |
| Marker | Same start through observing the helper's published PID file. This includes helper startup, file I/O and polling with a 1 ms sleep. The marker observer runs concurrently with submission. |
| Running | After both observations, time through confirming the matching running record and PID, including retries of accepted snapshots. |
| Read | Only the successful running status GET within that interval. |
| Stop | Stop request through decoded acknowledgement. The command requested zero grace and had a 60-second safety timeout. |
| Exit | Same stop origin through an independent waiter observing the pinned [Windows process handle][windows] or [Linux pidfd][linux] signal. Includes observer scheduling. |
| Final | Same stop origin through a waiting GET after acknowledgement, requiring a stopped outcome with matching PID, request ID and stop time. |

Exit measures one command with no descendants. It cannot establish
cleanup of a process tree. Final includes the stop request and a second
round trip. It is distinct from the [completion notification measurement](2027-01-m4-hosted.md#waiting-for-completion)
that begins at the recorded finish time.

## Reading the evidence

Each [run] artifact contains `revision.txt`, `environment.txt` and
`rows.jsonl`. Exclude round zero. Group the six remaining blocks by
mode and pool the 100 rows per mode. Sort each metric independently
and take positions 50, 95, 99 and 100, counting from one. The p99 is
the second largest observation. Do not subtract percentiles to infer
the duration of a phase. Compute approximate writer throughput from
each block's completed writes divided by elapsed seconds.

[run]: https://github.com/bhilton/remote-agent/actions/runs/53200507536
[workflow]: https://github.com/bhilton/remote-agent/blob/7f3d855eb2ade0982e7e64af165ced76f670db00/.github/workflows/latency.yml
[controller]: https://github.com/bhilton/remote-agent/blob/7f3d855eb2ade0982e7e64af165ced76f670db00/experiments/perf/latency_test.go
[writers]: https://github.com/bhilton/remote-agent/blob/7f3d855eb2ade0982e7e64af165ced76f670db00/experiments/perf/load_test.go
[windows]: https://github.com/bhilton/remote-agent/blob/7f3d855eb2ade0982e7e64af165ced76f670db00/experiments/perf/watch_windows_test.go
[linux]: https://github.com/bhilton/remote-agent/blob/7f3d855eb2ade0982e7e64af165ced76f670db00/experiments/perf/watch_linux_test.go
