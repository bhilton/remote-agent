# Linux cgroup startup and admission observations

On 22 December 2026 we investigated two failures in the hosted Ubuntu
24.04 ARM64 tests for Q51.

* In [the first pull request run](https://github.com/bhilton/remote-agent/actions/runs/51173701264),
  the root service started an agent for `TestCgroupLifecycle/graceful`.
  Before the first command, containment was unavailable and cleanup was ready.
* In [the push run](https://github.com/bhilton/remote-agent/actions/runs/51198882373/attempts/1),
  a fresh start in `TestCgroupConcurrentAdmission` received HTTP 503
  `cleanup_unconfirmed` under the ordinary runner account.

Neither original failure captured the underlying agent error. The experiments
below establish mechanisms that produce these symptoms. They cannot identify
the exact error in either original run.

## Reproduction

The [first comparison](https://github.com/bhilton/remote-agent/actions/runs/51199693768)
used the agent from `63e131a` with a separate diagnostic harness on hosted
ARM64 and x86-64. Both ran kernel `7.0.0-1020-azure` with four CPUs. Each
account ran in its own transient systemd service with `Delegate=yes`.

| Exercise per architecture | ARM64 failures | x86-64 failures |
| --- | ---: | ---: |
| Graceful lifecycle as root | 0 / 10 | 0 / 10 |
| Fresh agent and initial status as root | 1 / 1,500 | 1 / 1,500 |
| Direct containment check as root | 0 / 15,000 | 0 / 15,000 |
| Concurrent admission as the runner | 1 / 50 | 2 / 50 |

The startup loop used a fresh state directory and explicit cgroup containment
each time. Both failures logged `probe population true, want false`. Each
concurrency trial ran eight controllers with up to 25 starts apiece. All
three failures reported cleanup unready and logged an unsuccessful open of
`cgroup.events` with `ENOENT`. Counts are per trial. Timing and scheduling
affect the results, so these samples do not estimate production failure rates.

## Why startup can fail

At `63e131a`, the [probe](https://github.com/bhilton/remote-agent/blob/63e131a/internal/runner/containment_linux.go#L60-L106) verified placement,
membership, signal delivery and a SIGKILL exit after writing to `cgroup.kill`.
It then checked for an empty group once. Waiting for the helper establishes
its exit status. Linux can still count an exiting task in the group.

In upstream Linux 7.0, [exit notification](https://github.com/torvalds/linux/blob/v7.0/kernel/exit.c#L925-L952)
precedes the [scheduler's final task switch](https://github.com/torvalds/linux/blob/v7.0/kernel/sched/core.c#L4886-L4898).
[Task removal](https://github.com/torvalds/linux/blob/v7.0/kernel/cgroup/cgroup.c#L6649-L6667)
updates the [population counters](https://github.com/torvalds/linux/blob/v7.0/kernel/cgroup/cgroup.c#L853-L872)
read by [cgroup.events](https://github.com/torvalds/linux/blob/v7.0/kernel/cgroup/cgroup.c#L3578-L3583).
The kernel [documents the gap during removal](https://github.com/torvalds/linux/blob/v7.0/kernel/cgroup/cgroup.c#L5855-L5873).
This also explains how the subsequent directory removal can succeed.

Under [ADR 0051](../adr/0051-linux-command-containment.md), the
[probe](../../internal/runner/containment_linux.go) now reads population
immediately after verifying SIGKILL exit and every 1 ms while populated.
It uses the time remaining in the original five-second probe deadline.
Cancellation, timeout, a read error or failure to remove the empty group
fails the check. Only the population read repeats during this wait.

The [agent](../../internal/agent/agent.go) retains the failed capability
check until restart. Diagnostics remain available while new commands are
refused with `containment_unavailable`.

## Why admission can fail

During command group removal, [inspection](../../internal/cgroup/group_linux.go)
can still open and verify the group directory while its events file is
unavailable. At `63e131a`, [readiness](https://github.com/bhilton/remote-agent/blob/63e131a/internal/cgroup/readiness_linux.go#L90-L95) immediately
repeated the inspection once. Both reads can fall within this interval.
Only absence of the group under its verified parent proves removal.

Under [ADR 0052](../adr/0052-linux-cgroup-recovery.md), the
[status and admission check](../../internal/cgroup/readiness_linux.go)
retries only `ENODEV` or `ENOENT` opening or reading `cgroup.events` in a
verified group. It reassesses the same owner immediately, then at 1 ms
intervals. All owners in one assessment share a 10 ms deadline starting
with the first delayed retry. Each retry refreshes runner lock and
completion evidence and verifies delegation and group identity on
inspection. Readable population follows the usual admission rules.
Unresolved errors block new work.

The [tracker](../../internal/tracker/readiness_linux.go) rechecks on subsequent
requests, so this failure can clear without restarting the agent.

## Observations after failure

The [instrumented comparison](https://github.com/bhilton/remote-agent/actions/runs/51200726510)
kept the original errors. Only after an error did it repeat the same
read-only check for up to 100 ms, measuring from the start of those extra
observations. It sent no further signals and attempted no additional removal.

| Observation | ARM64 | x86-64 |
| --- | ---: | ---: |
| Startup failures | 3 / 5,000 | 3 / 5,000 |
| Time to observe empty | 951–2,089 µs | 480–963 µs |
| Concurrent trials with a refused start | 3 / 120 | 2 / 120 |
| Time to verify absence | 14–171 µs | 30–34 µs |

All six helpers had exited by SIGKILL. The same probe group reported empty
after 25 to 188 additional reads. All five refused starts returned HTTP 503
`cleanup_unconfirmed`. The first read of `cgroup.events` failed with
`ENODEV`, then reopening it failed with `ENOENT`. One further inspection
verified the original parent and found the command directory absent.
Each service ended with only the audit shell and no child groups.

These observations distinguish delayed population accounting at startup
from concurrent directory removal during admission. They establish neither
an upper bound on either interval nor a safe number of reads.

## Verification on 23 December 2026

The [instrumented stress run](https://github.com/bhilton/remote-agent/actions/runs/51240782053)
timed startup retries from the first populated result and admission retries
from the beginning of the second owner assessment. It appended one observation
after each retry sequence. The [second run](https://github.com/bhilton/remote-agent/actions/runs/51241179174)
used the final agent without instrumentation. Each architecture ran 5,000
fresh starts and 15,000 direct probes as root, then 120 concurrent trials
with 24,000 commands as the ordinary account per run. Audits checked for
surviving processes and subgroups after each phase.

All trials passed in both runs, and all twelve audits found only the
service shell and no subgroups. Retry counts below come exclusively
from the instrumented run. Of the 40,000 fresh starts and direct
probes across both architectures, eight saw the helper still counted after
exit. All eight confirmed drain on the next read, 1.11–1.14 ms later.

| CPU | Fresh starts retried | Direct probes retried | Immediate owner rechecks | Delayed owner rechecks |
| --- | ---: | ---: | ---: | ---: |
| ARM64 | 3 | 3 | 300 | 0 |
| x86-64 | 1 | 1 | 375 | 1 |

These counts are per owner assessment across status and start requests.
The one delayed recheck followed an inconclusive immediate recheck and
confirmed safety 2.25 ms after reinspection began. For cases resolved on
the immediate recheck, median elapsed time was 104 µs on ARM64 and 158 µs
on x86-64. Reinspection includes fresh runner lock and completion checks.

### Healthy request latency

The [paired comparison](https://github.com/bhilton/remote-agent/actions/runs/51241179238)
used uninstrumented builds of `63e131a` (A) and the candidate (B) on each
host. A controller reused a loopback HTTP connection to a developer-mode
agent with explicit cgroup containment in a delegated ordinary-user service.
For both idle and ten active commands, the controller ran four ABBA cycles.
Each block discarded ten warmups per endpoint and timed 100 status requests
and 100 fresh starts of `/usr/bin/true`. Timing included reading the HTTP
response. Waiting for completion and verifying retirement occurred outside
the timer. Each cell below gives median / 95th percentile in microseconds
over 800 requests per build.

| CPU | Active | Request | A, run 1 | B, run 1 | A, run 2 | B, run 2 |
| --- | ---: | --- | ---: | ---: | ---: | ---: |
| ARM64 | 0 | ready | 160 / 203 | 162 / 213 | 163 / 222 | 166 / 223 |
| ARM64 | 0 | start | 1196 / 6131 | 1150 / 1445 | 1273 / 5241 | 1243 / 1516 |
| ARM64 | 10 | ready | 869 / 1024 | 872 / 1054 | 879 / 1063 | 883 / 1043 |
| ARM64 | 10 | start | 1783 / 2115 | 1775 / 2086 | 1901 / 2221 | 1899 / 2216 |
| x86-64 | 0 | ready | 95 / 134 | 93 / 134 | 134 / 172 | 135 / 172 |
| x86-64 | 0 | start | 1048 / 1672 | 1049 / 3740 | 952 / 6829 | 938 / 1596 |
| x86-64 | 10 | ready | 914 / 1019 | 916 / 1031 | 1038 / 1138 | 1038 / 1138 |
| x86-64 | 10 | start | 1756 / 2323 | 1757 / 2259 | 1795 / 2211 | 1794 / 2202 |

Median readiness moved by less than 5 µs in each comparison. With ten
active commands the median start changed by less than 10 µs. Idle start
tails varied substantially. On x86-64 the candidate's 95th percentile
exceeded the baseline in the first run and fell below it in the second.
The [preliminary comparison](https://github.com/bhilton/remote-agent/actions/runs/51240782443/attempts/1)
also had an elevated x86-64 idle status tail that did not recur on
[repeat](https://github.com/bhilton/remote-agent/actions/runs/51240782443/attempts/2).
These measurements cannot establish a tail latency bound or a speedup.

### Routine test cost

The diagnostic loops, instrumented runs and HTTP comparisons used
temporary workflows. Routine Linux coverage includes four
[probe tests](../../internal/runner/probe_wait_linux_test.go) and three
[assessment tests](../../internal/cgroup/transition_linux_test.go).
Their waits use virtual time.
On the local Ubuntu ARM64 VM, three batches of 100 repetitions took
6–8 ms per batch for the runner tests and 13–16 ms for the cgroup tests
using prebuilt binaries. The
[delegated ownership test](../../internal/cgroup/owner_linux_test.go) also
exercises two delayed retries per account, each requesting 1 ms of sleep.
These measurements exclude compilation and workflow setup.
