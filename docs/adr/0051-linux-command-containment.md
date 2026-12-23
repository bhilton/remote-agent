# 0051. Select Linux command containment at agent startup

- **Status:** accepted
- **Date:** 2026-12-22

## Context

On Ubuntu a child that [changed process groups](../experiments/2026-12-linux-process-tree.md)
survived a stop, a deadline and cleanup after parent exit. A controller
could start the next test while that child still wrote to the workspace.
A [private cgroup per command](../experiments/2026-12-linux-command-cgroups.md)
contained these children under both root and an ordinary account with
delegation. Running commands survived service restart (REL-4).

Standalone, desktop and recovery launches must remain possible (OPS-1,
PROC-8, PLAT-4, PRIV-1). An ordinary account may lack delegation.
Developers need a local launch without provisioning (ADR 0019).
Q51.2 settles the design. The [plan](../plan.md) tracks implementation
and verification. See [ADR 0052](0052-linux-cgroup-recovery.md) for recovery.

## Decision

### Selection

On Linux, select one mechanism for new commands for the life of the
agent. Use `processes.containment` in the configuration file (OPS-7).
An explicit value wins in both modes. Accept only `cgroup` and
`process_group`. Reject unknown values and reject the setting on other
operating systems as configuration errors.

| Launch | Default | Scope of stop, deadline and leftover cleanup |
| --- | --- | --- |
| Linux in normal mode | `cgroup` | The command's private cgroup v2 subtree |
| Linux with `--dev` | `process_group` | Members of the original process group |
| macOS | `process_group` | Members of the original process group |
| Windows | `job_object` | Members of the command's job |

Warn at startup whenever `process_group` is selected, including by default.
Explain that descendants changing groups may outlive a reported stop or
exit and escape the leftover count (PROC-5, PROC-6, PROC-11). Developers
can select `cgroup` to exercise production behavior without setting up TLS.
For Linux installations without delegation, selecting `process_group`
explicitly in normal mode accepts that limitation. Never downgrade
automatically. A start request cannot override the installation policy.

### Availability and admission

Report two required fields on `GET /v1/agent` (OPS-8).

- `process_containment` names the selected mechanism from the table,
  even if it is unavailable.
- `process_containment_available` is a boolean recording the startup
  check for that mechanism. A successful check cannot guarantee that a
  particular command will start. The runner must enforce placement on
  every launch.

Check availability as the serving account before admitting work. For
`cgroup`, check for usable delegation and the facilities needed for
placement, signaling, forced termination and observing completion.
Elevation alone cannot establish this. Log the cause of failure. Keep
the result until restart so a repair takes effect at a known boundary.

Use a bounded helper from the same binary in a fresh private cgroup.
Verify placement, population, delivery of a graceful request, forced
termination, exit and removal. The helper has its own lifetime limit
in case the agent disappears. The probe creates no tracked request.
Checking permissions alone could miss a denied placement or signal.
Process groups and job objects have no separate delegation prerequisite.
Report them as available and enforce creation when launching a command.

After verifying the helper's SIGKILL exit, require an empty group before
removal. Linux can [still count the reaped helper](../experiments/2026-12-cgroup-startup.md).
Read immediately and check again at 1 ms intervals only while populated,
within the original five-second probe deadline. Cancellation, timeout,
observation errors and failed removal all fail the probe. Repeating the
whole probe could hide a failed capability check.

Before preparing a workspace, the controller checks the pinned version,
`request_index_complete`, the selected mechanism, its availability and
`process_cleanup_ready` (ADR 0052).
A controller requiring cgroups must reject a weaker selection or
missing evidence even when the agent accepts commands. These fields
describe new launches. A surviving runner retains its own policy.

Preserve the [start and retry rules](0027-start-requests.md) in this order.

1. Validate the request and handle unambiguous retained IDs, including
   conflicts and unreadable records. A repeat launches nothing.
2. If request recovery is incomplete, return 503 `request_index_incomplete`
   for every remaining start.
3. Require the original serving instance for new work (ADR 0053).
4. If containment is unavailable, return 503 `containment_unavailable`
   for all remaining starts, including anonymous requests. Create no
   record, reserve no ID and start no runner. Keep diagnostics, files and
   management of readable processes available. After repair and restart,
   reconcile any uncertain submission before authorizing new work.
5. Before admitting new work also check for unresolved abandoned work
   (ADR 0052). This condition can clear without a restart.
6. After acceptance any supplied ID remains reserved. If placement fails
   before execution, record `start_failed` with a diagnostic. A matching
   retry with that ID returns the same process. Never retry with a weaker
   mechanism or infer non-execution from runner loss (ADR 0029).

### Ownership

For cgroup containment the installation provides a delegated subtree.
The shipped systemd unit enables `Delegate=yes` and keeps
`KillMode=process` (ADR 0040).
The agent passes its selection in the internal runner invocation. Keep it
out of the client request and its fingerprint. The runner reads no agent
configuration and makes no request to systemd.

For `cgroup`, the runner creates a private group and places the command
there at creation, before it can fork. The agent, runner and unrelated
commands stay outside it. The runner owns graceful stop, escalation,
checking for survivors and removing its empty group, including on a
failed launch. Never target the entire service group.

After ordinary exit with `leftover_children: keep`, leave the retained
children running. Reclaim the group only after it empties.
A client stop or deadline while the command runs overrides `keep`.
The runner lock remains the only liveness test for the runner. A populated
group can outlive its runner. Recovery must distinguish intentional
retention from abandoned work before acting (ADR 0052).

## Alternatives considered

- **Require cgroups on every Linux launch.** A local developer could
  start the server but be unable to run a command without provisioning.
- **Choose according to available permissions.** A deployment change
  could weaken cleanup between jobs without operator consent.
- **Let each request choose.** A caller could weaken the installation's
  guarantee and retries would need additional identity rules.
- **Fail startup if containment is unavailable.** This would cut off
  diagnostics and access to work surviving an agent restart.
- **Track descendants by ancestry or request systemd scopes.** A snapshot
  can miss a fork or reparenting. Direct placement avoids that race and
  the per-command service manager dependency (ADR 0040).

## Consequences

This manages trusted workloads. A command with write access to the
delegated hierarchy, even under the same ordinary account as the agent,
may deliberately move work outside its group. Work launched by an
independent service can also fall outside the tree.

Test the Linux defaults independently, both explicit overrides, invalid
settings, the warning and both reported fields. Verify refusal and replay
with each admission failure and both together. Force a placement failure
after acceptance and prove no command ran. Restart with a different
selection or a failed startup check. Verify that replay returns the
original process and that its runner can still stop the original tree.

Where containment is incidental, portable Linux tests can select process
groups explicitly in either transport. Require delegated Linux CI coverage
of group and session changes, retention and restart. A passing
process-group run cannot qualify cgroup behavior.

### Delegated CI (Q51.5a and Q51.5b.1)

Run the delegated tests in both Ubuntu 24.04 test jobs on pull requests
and pushes to main. Use the existing jobs to reuse the Go build cache
and the portable acceptance bundle. A scheduled check could miss a
regression before merge. Extra hosted jobs would repeat setup.

Run the probe, ownership, runner and portable cgroup tests under the
ordinary runner account and root in separate transient system services
with `Delegate=yes`. Check the effective account. Require positive
evidence for each case and critical subtest. Missing delegation, a skip,
an empty selection, a failed command or a surviving test process or
group must fail the check. Check for survivors before service teardown
can hide them. Bound the service lifetime and clean up on failure.
Keep the shipped-unit lifecycle case separate (ADR 0048). The temporary
test services provide delegation only and do not qualify desktop or
recovery installations. Local tests remain opt-in.

Run three children in each runner case so they share one deadline or
grace period. Check their actual process groups, sessions and cgroup
membership before triggering the action. Nest the new-session child to
exercise recursive cleanup. Require a separate result for each child so
dropping one arrangement cannot leave CI green. A mixed response to
SIGTERM checks that one holdout still causes escalation after the
others exit.

### Standalone CI (Q51.5b.2b)

On both Ubuntu architectures run the portable harness in a separate
transient system service under the ordinary account with `Delegate=no`.
The harness launches the agent directly. Verify the effective account,
cgroup v2 membership and delegation setting. Independently require
permission denial when creating a child cgroup. Ambient permissions
vary, and root can have access even without delegation. Apply the same
pass, timeout and survivor checks as for delegated tests.

Use the same state and credentials across three normal-mode launches.
Start a process tree with explicit process groups. Restart with the real
default and require unavailable containment, continued diagnostics,
file access, replay and control of the surviving tree. Reject fresh starts
without running a command or reserving an ID. Restart with explicit
process groups and verify that the refused request can run and be
replayed. Check the normal-mode cgroup override and both developer-mode
selections separately. This verifies standalone behavior under a known
permission restriction. The shipped unit, desktop sessions and recovery
environments require their own qualification.
