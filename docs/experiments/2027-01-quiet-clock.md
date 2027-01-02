# Quiet commands on different clocks

2027-01-01 UTC · PROC-5, PROC-6, PROC-9, PROC-11

**Keep one absolute controller deadline from before submission.** Two
read timeouts and a reconnect consumed part of the four-second budget.
The controller still requested stop at 4.000–4.007 seconds whenever its
budget expired. A quiet command could also finish normally, hit a nested
tool limit or reach the runner deadline first. No agent change is indicated.

## What decides the result

| Observation | Meaning for the framework |
| --- | --- |
| A wait returns `running` | The server's wait interval elapsed. Continue observing the same command. |
| Reading the wait reply times out | The client has no new snapshot. Retry by known process ID within the original budget. |
| An operation records `timeout` | Apply workload policy to that tool result. The executor itself can exit zero. |
| The agent reports `timed_out` | The runner enforced the command limit on its own clock. |
| The controller deadline expires | Request stop once for the known command and bound reconciliation separately. Preserve expiry even if a finished reply arrives. |

This follows [runner timing](../adr/0014-stopping-a-process.md),
[wait semantics](../adr/0016-waiting-for-completion.md) and
[framework supervision](../adr/0055-workload-example.md#remote-execution-q875a2a).
Silence alone cannot establish a hang. Use controller monotonic elapsed
time for the budget. Comparing wall timestamps across machines cannot
establish which deadline fired.

## Competing deadlines

The [probe] used the [workload supervisor](../../examples/workload/supervision.py)
and a silent 16-second sleep. Each row combines three ordinary trials and
three with two read timeouts. The request specified four seconds.
The probe allowed two more seconds for reconciliation. Times below are
controller seconds from just before calling the supervisor.

| Target timer rate | Controller stop call | Supervisor returned | Final agent outcome in all six |
| --- | --- | --- | --- |
| Twice as fast | None | 2.016–2.026 | `timed_out` |
| Stock | 4.003–4.007 | 4.016–4.024 | `timed_out` |
| Half as fast | 4.001–4.006 | 4.016–4.274 | `stopped` by client |

On stock builds the controller expired and requested stop, yet the runner
recorded its own timeout. The [runner](../../internal/runner/supervise.go)
polls for client requests while its timer runs. A stop call does not
establish which signal path won. Retain both observations.

For the retry trials the first two waits used the same client with
a 450 ms read timeout. Both raised `AgentTimeoutError`. A Python audit
hook recorded a fresh socket connection attempt on the second wait.
The supervisor retried after each 250 ms pause. The third wait began
1.417–1.449 seconds into the attempt using the submission client's
30-second read timeout. Each trial submitted once and every wait and stop
used that same process ID. Recovery of a [lost submission](2027-01-read-only-recovery.md)
is a separate problem.

Three additional slow-target trials held successful wait and stop replies
inside the probe until the supervisor returned. The underlying waits saw
completion, but the caller still had only `accepted` and the earlier read
timeout diagnostic at 6.005 seconds. A separate GET then showed `stopped`
and confirmed cleanup. Treat such a return as unresolved until fresh
evidence arrives. The diagnostic alone cannot establish a continuing outage.

## Controls

- **Wait expiry.** For a 22-second sleep on the stock agent, the default
  wait returned `running` after 20 seconds. The command exited zero
  and the supervisor returned at 22.025 seconds. With
  one-second waits and a 2.7-second sleep, the first wait took about
  0.5, 1 or 2 seconds according to target rate. All nine commands exited
  zero before the eight-second controller limit.
- **Tool timeout.** The real [workload exec](../../examples/workload/reference/exec.go)
  ran a 16-second sleep with a one-second tool limit under a six-second
  outer budget. All nine operation records said `timeout` with confirmed
  cleanup. All nine executors exited zero. Supervisor return took
  0.527–0.532, 1.026–1.034 or 2.028–2.035 seconds from fastest to slowest.
  This exercised the tool directly, without a plugin deciding its verdict.
- **Runner alone.** Without controller intervention a two-second command
  limit produced `timed_out` after 1.014, 2.022 and 4.021 seconds respectively.

## Scope and replay

The [replay instructions][source] and [43 observations][data] cover
40 supervised commands and three runner controls. All supervised commands
had empty stdout and stderr and confirmed cleanup on final inspection.
The macOS controller used the installed Python 3.14 wheel over mutual TLS
to a disposable Ubuntu 24.04 ARM64 VM with delegated cgroup v2.

The [build overlay][build] halved or doubled only the runner deadline,
server wait interval and nested tool limit. Sleep, control polling,
grace periods, transport, controller and system clocks stayed unchanged.
This isolates deadline ordering. It does not reproduce physical clock
drift, certificate expiry, suspension (Q60) or Windows scheduling.
The ranges summarize local observations rounded to milliseconds.
Long-duration qualification remains [separate](../plan.md#remaining-machine-and-launcher-work).

[source]: https://github.com/bhilton/remote-agent/tree/21970f6b225eb30b945da0d6069221b18c6fc521/quiet-clock
[probe]: https://github.com/bhilton/remote-agent/blob/21970f6b225eb30b945da0d6069221b18c6fc521/quiet-clock/probe.py
[data]: https://github.com/bhilton/remote-agent/blob/21970f6b225eb30b945da0d6069221b18c6fc521/quiet-clock/results.jsonl
[build]: https://github.com/bhilton/remote-agent/blob/21970f6b225eb30b945da0d6069221b18c6fc521/quiet-clock/build.py
