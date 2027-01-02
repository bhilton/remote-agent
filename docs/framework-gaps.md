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

## One controller for two programs

The four integration questions have experimental answers. One part
of the third question still needs a combined demonstration. The
[stalled evidence probe](experiments/2027-01-stalled-evidence.md#what-had-to-overlap)
used fixture events and the reference plugin. It held the command open
after the tools finished. The [timeout probe](experiments/2027-01-recoverable-timeout.md#what-changed-between-cases)
changed the collector's expected mode for A. Neither shows a program
swap with the same live event and verdict handling.

Run a normal duration case and the diagnostic timeout case through the
same installed-client controller over mutual TLS. Change the input
workload only. Keep operation-specific checks in the workload fixture.
Give both fixtures one experiment-specific event format. The
[write and verify example](workload-events.md#example-format) requires
a terminal event immediately after failure, so it cannot describe a
subsequent diagnostic as another operation. Leave that contract intact.

- Receive ordered progress while the tools are active. A blocked optional
  callback must not hold up launches, completion or deadline enforcement.
- After verified drain and fresh replies from B and its child, run C
  once. The normal program passes. The diagnostic program reports A's
  failure even when C succeeds. Missing cleanup proof must prevent C.
- Compare final events and command status with independent observations
  of the tools. Bound the evidence worker's shutdown in the parent.
  Preserve any uncertainty about delivery separately from test success.

Keep this in an experiment. Identify the exact missing observation
before proposing a client or agent change. The [stop race](experiments/2027-01-stop-exit.md),
[quiet deadlines](experiments/2027-01-quiet-clock.md) and [two simulated
outages](experiments/2027-01-repeated-disconnect.md) have independent
controls and need no repetition for this comparison.

## Resolved for the sample tools

The [diagnostic trial](experiments/2027-01-recoverable-timeout.md)
used the real SDK and executor. A plugin could retain A's timeout as
a failure, verify B and its child still responded and run C once.
Losing the supervisor or the result prevented continuation. Each
workload owner still needs to decide whether a given diagnostic is
safe after that failure. The reference plugin skips C on failure.

## Control and recovery costs

The [controller comparison](experiments/2027-01-controller-waits.md)
supports bounded waits and larger pages for exhaustive scans. Hosted
measurements leave representative M4 systems, production histories
and actual network conditions open. Revisit indexed lookup only if
scanning with larger pages consumes the available recovery budget.

## Qualify deployment boundaries

First isolate the runtime question on a disposable Linux host without
GPUs. Give two unprivileged containers separate delegated cgroup v2
subtrees and private state. Record the runtime, account, visible mounts
and delegation settings. With read-only cgroups and default service
containment, require inspection to remain available and new commands
to be refused. A privileged container with the host hierarchy writable
would invalidate the isolation check.

In each container run the real prepared workload through the agent.
Verify nested placement from outside the containers. During a tool
timeout and, separately, executor death, check the affected processes
by original handles, the agent's cleanup report and continued progress
in the other container. Require a fresh response from the sibling and
verify that neither container can manage the other's subtree.
Distinguish a runtime unable to supply private delegation from a failure
of cleanup after successful placement. Keep the [admission rules](adr/0051-linux-command-containment.md)
unchanged. This rehearsal cannot establish GPU release or pod behavior.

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
