# Framework integration gaps

These are proposed experiments, ordered by the integration decisions
they inform. The [integration guide](framework-integration.md) describes
what to use today. The [requirements](design.md) and [plan](plan.md)
remain the basis for changes and qualification.

For each trial, distinguish public client observations from independent
process or device observations. Report what neither can prove. Keep
disruptive trials separate from ordinary tests.

## What can be used today

| Framework need | Evidence and limit |
| --- | --- |
| Clean up a script or executor | [Matched phases](experiments/2027-01-matched-phase.md) showed that a helper can escape a process group even on normal completion. Delegated cgroups and assigned jobs cleared the observed descendants after phase death under both launch forms. [Windows job assignment](experiments/2027-01-atomic-windows-job.md#runner-verification) covers creation. Job membership alone says nothing about device health. |
| Find a command after worker loss | [Read-only recovery](experiments/2027-01-read-only-recovery.md) found a unique retained record. A missing record cannot exclude an [in-flight start](experiments/2026-12-workload-supervision.md#a-start-still-in-flight). Whole-controller loss ends this attempt under the current scheduler model. |
| Supervise tools and evidence independently | [Stalled readers](experiments/2027-01-stalled-evidence.md) and [rotation](experiments/2027-01-evidence-recovery.md) support separate control and evidence workers. Timely control cannot restore missing bytes or resolve an ambiguous callback effect. |
| Operate background services and collect results | The [monitor](experiments/2027-01-background-monitor.md), [server](experiments/2027-01-background-server.md) and [artifact](experiments/2027-01-artifact-collection.md) trials used producer-specific checks. Each integration still needs its own readiness signal, final inventory and rules for partial evidence. |

## Resolved for the sample tools

The [diagnostic trial](experiments/2027-01-recoverable-timeout.md)
used the real SDK and executor. A plugin could retain A's timeout as
a failure, verify B and its child still responded and run C once.
Losing the supervisor or the result prevented continuation. Each
workload owner still needs to decide whether a given diagnostic is
safe after that failure. The reference plugin skips C on failure.

## 1. Measure the cost of control and recovery

For PERF-1, PROC-9 and PROC-12, compare the same work with and without
added network latency. The [hosted measurements](experiments/2027-01-m4-hosted.md) and
[storage pressure runs](experiments/2027-01-storage-latency.md) do not
select a waiting strategy for the installed Python client over a network.
Compare polling, bounded waits, waits with live follow and a short
submission wait with inline captured output for short commands.
Alternate order within short bursts, long quiet commands and concurrent
noisy tools. Report cold and warm connections separately.
Hold output, containment and completion checks constant. Record whether the agent
launched the command or adopted it after restart.

Measure first useful output, observed completion and final verified bytes
on one monotonic controller clock. PROC-9 measures from `finished_at` to
receipt. Keep process exit separate and report cross-machine intervals
only with a common clock or bounded timing uncertainty. Record requests,
reconnects, transferred bytes, connection reuse and target CPU, memory
and disk activity where available. Report lost output and missed
deadlines as failures. Repeat the [history scan](experiments/2027-01-read-only-recovery.md#search-cost)
at realistic retention and latency. Searching 5,002 records took 52 GETs
including inspection on loopback. Consider indexed lookup only if scans
consume the recovery budget. A faster miss still cannot fence late work.
Reserve performance targets for [representative M4 runs](plan.md#m4-performance).

## 2. Qualify deployment boundaries

Before shared-node use, have the cluster operator provision two disposable
pods on one node with separate GPUs and private workspaces. [Ordinary
pods](experiments/2026-12-workload-supervision.md#container-admission)
refused cgroup placement. Verify writable delegation restricted to each
pod, including nested placement. Repeat without delegation and require
admission failure without fallback. Kill one executor, then separately
lose its pod. Verify process exit and device release independently while
the sibling continues useful work. Pod deletion alone proves neither.

On uncertain release, withhold the assignment. The scheduler can fail
the attempt or resubmit on a safe assignment. Leave node repair and any
coordinated reboot to the cluster operator.

Repeat [planned outages](experiments/2027-01-repeated-disconnect.md)
with real power transitions and verify boot identity and sibling exclusion.
The [clock trial](experiments/2027-01-quiet-clock.md) injected timer rates.
Neither trial qualifies physical devices or replaces [PROC-4 and target
checks](plan.md#remaining-machine-and-launcher-work).
