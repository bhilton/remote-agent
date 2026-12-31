# Cost of delegated Linux tests in CI (Q51.5a)

The [first hosted run](https://github.com/bhilton/remote-agent/actions/runs/51146771297)
on 2026-12-22 UTC used 68 seconds of Ubuntu runner time for the delegated
steps combined. The two jobs ran in parallel. Windows Server 2022
finished last, 34 seconds after Ubuntu x86-64.

| Ubuntu 24.04 | Delegated step | Whole job | Prior job median (range) |
| --- | ---: | ---: | ---: |
| x86-64 | 33 s | 204 s | 168 s (160–201 s) |
| ARM64 | 35 s | 153 s | 113 s (110–119 s) |

The CI workflow took 239 seconds from the first job starting to the
last job finishing. The five preceding successful main pushes had a
median of 229 seconds (165–408 seconds). A Windows job finished last
in every sample. Job start times and unrelated steps vary, so the
difference between workflow durations cannot isolate the added cost.

The [CI workflow](../../.github/workflows/ci.yml) keeps the expanded
Q51.5b matrix in both Ubuntu jobs. Times and pass counts describe the
linked revisions. The portable suite guide defines current coverage.

* The [delegated tests](../../acceptance/bundle/README.md#linux-delegated-cgroup-tests)
  run under the ordinary account and root in separate transient services
  with `Delegate=yes`. They cover containment and recovery
  ([ADR 0051](../adr/0051-linux-command-containment.md),
  [ADR 0052](../adr/0052-linux-cgroup-recovery.md)).
* The [standalone tests](../../acceptance/bundle/README.md#linux-standalone-tests-without-delegation)
  require an ordinary account with `Delegate=no` and verified denial of
  child cgroup creation. The [harness](../../acceptance/bundle/check-cgroups.sh)
  checks both transient service modes for survivors before teardown.
* The [portable step](../../acceptance/bundle/check.sh) runs the
  [shipped unit](../../acceptance/bundle/README.md#linux-service-restart-case)
  through restart, stop and start, and automatic replacement under both
  accounts with the unit's own delegation and restart policy
  ([ADR 0048](../adr/0048-headless-linux-service.md)).

## Repeating the measurement

Use the [CI workflow](../../.github/workflows/ci.yml) on both Ubuntu
architectures. The reference run used revision `2f1f52a`. The main
pushes, newest first, were `17c844c`, `d808205`, `4a7ea8c`, `3585479`
and `9448d49`. All passed on their first attempt.

Read `gh run view <run-id> --json jobs`. Select the two Ubuntu jobs
because skipped steps can appear in other jobs. Subtract `startedAt` from
`completedAt` for the delegated step and for each job. For the CI span use
the earliest start and latest completion across all jobs. This excludes
initial queuing and the separate vulnerability workflow.

The first delegated step included extracting the archive, building
three internal test binaries, starting transient services, running the tests
and checking cleanup. In each Ubuntu job log, verify the ordinary and
root service completion messages. Each account produced seven case
passes and 18 subtest passes, including all eight concurrent controllers.

## Three descendants per runner case (Q51.5b.1)

The [expanded matrix](https://github.com/bhilton/remote-agent/actions/runs/51155284627)
at `61f7d28` added about 4.4 seconds of runner tests per Ubuntu job.
Both accounts ran sequentially within each job. The two architectures
ran in parallel. Windows finished last at 224 seconds, 25 seconds after
Ubuntu x86-64. That Ubuntu job finished last in two of the three
baseline runs, so the extra time can affect other runs.

| Ubuntu 24.04 | Runner test, ordinary / root | Both accounts, baseline median | Added time | Delegated step, baseline median → measured |
| --- | ---: | ---: | ---: | ---: |
| x86-64 | 8.32 / 8.22 s | 12.10 s | 4.44 s | 34 → 38 s |
| ARM64 | 8.22 / 8.23 s | 12.13 s | 4.32 s | 35 → 38 s |

For each architecture, sum the two `TestCgroupDelegated` durations in
each log before taking the median across runs
[51146771297](https://github.com/bhilton/remote-agent/actions/runs/51146771297),
[51147891066](https://github.com/bhilton/remote-agent/actions/runs/51147891066)
and [51149004560](https://github.com/bhilton/remote-agent/actions/runs/51149004560).
The mixed case took 2.28 seconds per account, including a two-second
grace period. The other scenarios share each wait across three children.
The whole step also includes setup and unrelated tests, so its increase
differs from the runner test measurement. Each account completed seven
cases and 40 subtests, including all 21 descendant checks.

## Controller lifecycle and recovery (Q51.5b.2a)

The [first complete run](https://github.com/bhilton/remote-agent/actions/runs/51174963103)
at `dd1c312` added about 19 seconds per Ubuntu job. The two architectures
run in parallel. Each runs the controller tests twice, once under the
ordinary account and once as root. Each account passed eight cases and
70 subtests, including 24 checks of descendants through the controller.

| Ubuntu 24.04 | Lifecycle, ordinary / root | Delegated step, baseline median | Measured step | Increase |
| --- | ---: | ---: | ---: | ---: |
| x86-64 | 9.54 / 9.54 s | 38.5 s | 57 s | 18.5 s |
| ARM64 | 9.53 / 9.52 s | 38 s | 57 s | 19 s |

Read the two `TestCgroupLifecycle` durations per job from the delegated
step log. They account for nearly the entire increase. Retention and
recovery check three children within their existing waits.

The baseline uses four first-attempt successes with the runner matrix,
[51155284627](https://github.com/bhilton/remote-agent/actions/runs/51155284627),
[51157910640](https://github.com/bhilton/remote-agent/actions/runs/51157910640),
[51165427032](https://github.com/bhilton/remote-agent/actions/runs/51165427032)
and [51167096666](https://github.com/bhilton/remote-agent/actions/runs/51167096666).
Ubuntu x86-64 finished last in two of those runs and in the measured
run. The measured CI span was 227 seconds against a baseline median
of 219.5 seconds. Other jobs and steps vary, so this difference does
not isolate the lifecycle cost.

An [earlier run](https://github.com/bhilton/remote-agent/actions/runs/51173701264)
was excluded because the ARM64 root agent reported cgroup containment
unavailable before the graceful scenario could start. Other agents in
that service passed. The log lacked the startup probe error, so the
cause remains unknown. The [startup study](2026-12-cgroup-startup.md)
reproduced the symptom with delayed population accounting. The
[readiness check](../../acceptance/cgroup_linux_test.go) now includes
agent stderr on failure to preserve that diagnostic.

## Standalone operation without delegation (Q51.5b.2b)

The [first run](https://github.com/bhilton/remote-agent/actions/runs/51245175114)
at `2a4ea9e` ran the standalone check in a separate step in both Ubuntu
jobs. Each ordinary account passed the three-launch lifecycle and all
three selection checks. Both services verified cleanup before teardown.
All four delegated services also completed with 78 passes each.

| Ubuntu 24.04 | Standalone case | Service runtime | Full step | Ubuntu job, baseline median → measured |
| --- | ---: | ---: | ---: | ---: |
| x86-64 | 0.46 s | 486 ms | 1 s | 236 → 240 s |
| ARM64 | 0.46 s | 488 ms | 1 s | 160.5 → 172 s |

Read the case duration and systemd service runtime from the standalone
step log. The full step includes archive extraction, service launch and
the survivor audit. GitHub reports its timestamps at one-second precision.
The jobs run in parallel. Use the separate step to measure the added
work, since unrelated steps also vary.

The baseline uses four first-attempt successes with the same delegated
matrix, [51174963103](https://github.com/bhilton/remote-agent/actions/runs/51174963103),
[51175988202](https://github.com/bhilton/remote-agent/actions/runs/51175988202),
[51241942235](https://github.com/bhilton/remote-agent/actions/runs/51241942235)
and [51242762261](https://github.com/bhilton/remote-agent/actions/runs/51242762261).
The measured CI span was 240 seconds against a median of 248 seconds.
Ubuntu x86-64 finished last in the measured run and three baseline runs.

## Single commands across service restarts (Q51.5b.3a)

The [hosted run](https://github.com/bhilton/remote-agent/actions/runs/51266789304)
at `8f63988` exercised all three events as root and as the ordinary
runner account. Each event used a fresh copy of the shipped system unit.

| Ubuntu 24.04 | Account | Restart | Stop and start | Kill main | Three events |
| --- | --- | ---: | ---: | ---: | ---: |
| x86-64 | Root | 0.93 s | 0.93 s | 5.99 s | 7.85 s |
| x86-64 | Ordinary | 0.96 s | 0.95 s | 6.09 s | 8.00 s |
| ARM64 | Root | 0.82 s | 0.83 s | 5.89 s | 7.54 s |
| ARM64 | Ordinary | 0.82 s | 0.83 s | 5.84 s | 7.49 s |

The ordinary subtotal includes setup and teardown. Most of it comes
from automatic recovery, which includes the shipped five-second restart
delay. Keep that delay in the test so a policy change is visible.

| Ubuntu 24.04 | Lifecycle | Portable step | Whole job |
| --- | ---: | ---: | ---: |
| x86-64 | 7.84 → 16.47 s | 29 → 40 s | 240 → 279 s |
| ARM64 | 7.85 → 15.52 s | 14 → 21 s | 168 → 180 s |

Each pair shows the baseline median and the measured duration.
Read the first `TestSystemdLifecycle` pass in each portable step log.
It includes the root placement failure and excludes the separate
short-timeout rerun. The jobs run in parallel. The CI span from the
first job start to the last finish changed from 240 to 279 seconds.
Ubuntu x86-64 finished last. Its race tests took 83 seconds against
a median of 71, Go setup 15 against 8 and vet 24 against 18. Use the
ordinary subtotal to isolate the added cases. The full lifecycle grew
by 8.63 seconds on x86-64 and 7.67 seconds on ARM64.

The five first-attempt successes with the same root cases were
[51241942235](https://github.com/bhilton/remote-agent/actions/runs/51241942235),
[51242762261](https://github.com/bhilton/remote-agent/actions/runs/51242762261),
[51245175114](https://github.com/bhilton/remote-agent/actions/runs/51245175114),
[51245904475](https://github.com/bhilton/remote-agent/actions/runs/51245904475)
and [51262776233](https://github.com/bhilton/remote-agent/actions/runs/51262776233).
The first two predate the separate standalone step.

## Command trees across service replacement (Q51.5b.3b)

The [hosted run](https://github.com/bhilton/remote-agent/actions/runs/51328725424)
at `d01af1d` used the same six service replacements as Q51.5b.3a.
Each verified the three child arrangements, replay, an independent
command and termination of the original tree. The two automatic
replacements each include a two-second grace period for the child
that ignores the graceful signal.

| Ubuntu 24.04 | Graceful stop | Mixed stop | Sibling |
| --- | ---: | ---: | ---: |
| x86-64 | 0.72–0.73 s | 2.72–2.73 s | 0.26 s |
| ARM64 | 0.71–0.76 s | 2.71 s | 0.26–0.27 s |

Read the `stop` and `sibling` subtest durations from the first
`TestSystemdLifecycle` run. Ranges cover both accounts. The stop
subtest includes confirming cleanup, checking output, admitting a
short command and waiting for the service to drain. The sibling
subtest includes starting and stopping the independent command.

| Ubuntu 24.04 | Lifecycle | Short-timeout rerun | Portable step | Whole job |
| --- | ---: | ---: | ---: | ---: |
| x86-64 | 16.29 → 24.94 s | 0.83 → 1.67 s | 40 → 49 s | 260 → 281 s |
| ARM64 | 15.52 → 22.89 s | 0.79 → 1.38 s | 21 → 29 s | 176 → 168 s |

Each pair compares the baseline median with the measured run. The
baseline includes the two runs of [PR 123](https://github.com/bhilton/remote-agent/pull/123)
and its push to main,
[51266789304](https://github.com/bhilton/remote-agent/actions/runs/51266789304),
[51267712753](https://github.com/bhilton/remote-agent/actions/runs/51267712753)
and [51323595891](https://github.com/bhilton/remote-agent/actions/runs/51323595891).

The six events and placement failure together grew by 8.65 seconds
on x86-64 and 7.37 seconds on ARM64. The two grace periods account for
about four seconds on each host. The portable step also reruns root
restart with a short shutdown timeout. Ubuntu x86-64 finished last.
The CI span grew from a median of 260 seconds to 281 seconds, including
variation in steps outside the portable suite.
