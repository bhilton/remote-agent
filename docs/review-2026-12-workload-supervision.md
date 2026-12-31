# Workload supervision and recovery

**Discussion only.** These recommendations are for future review. They
change no requirements, API guarantees, accepted decisions or milestone
priorities. The baseline for the observations is `6adf1d1`. Check the
[design](design.md), [accepted decisions](adr/) and [HTTP contract](../api/openapi.yaml)
before taking up a proposal. See the [experiments and reproduction steps](experiments/2026-12-workload-supervision.md)
for the Windows, Linux, Kubernetes and controller measurements.

## Where to start

The smallest useful changes address two different problems. On Windows,
protect an assigned command against runner loss. In the framework, keep
a pending cleanup observation from triggering an unnecessary retry.
Neither needs a new agent endpoint.

| Evidence | Recommendation for review |
| --- | --- |
| The Windows candidate ended the command and child in six of six runner crashes under `stop`. Kept commands still ran. | Evaluate conditional kill on close independently of a launcher rewrite or removal of `keep`. |
| In 25 of 40 passing HTTPS attempts the example returned false while cleanup was pending. All confirmed on the next lookup. | Reconcile cleanup separately by process ID within the remaining budget. Preserve the original verdict and evidence. |
| The Linux operation's descendants survived its supervisor in all 18 trials. Selective cgroup termination spared the sibling. | Let the workload continue after an expected timeout only when the operation's cleanup is established. |
| Ordinary pods refused cgroup placement. A new process group escaped outer cleanup in the Linux control. | Require verified nested containment for independent cleanup. Offer disposable attempts with weaker guarantees only where acceptable. |
| A delayed first submission ran after the supervisor had returned. | Account for outstanding requests before a scheduler retry can touch the same resources. |
| Captured output filled state and blocked a client stop. The runner deadline still worked in both trials. | Give supervised work finite local deadlines and keep bulk artifacts off the control volume where possible. |

## What should happen when the executor dies?

Fail the attempt, preserve the evidence and let the surviving runner
clean up the command. An executor crash alone is poor grounds for a
reboot. Ask three separate questions before assigning more work.

1. **What happened to the test?** An exit code alone cannot establish
   that the workload passed or that all required evidence arrived.
2. **Are the processes gone?** A finished command can still have live
   descendants. A termination request or a leftover count cannot prove
   that the containment boundary emptied.
3. **Can the resources be reused?** Even an empty boundary says nothing
   about driver state, persistent changes or traffic from a remote peer.

On a persistent machine, block reuse of affected resources while cleanup
or device health remains uncertain. For a disposable test pod, finish the
attempt and ask the infrastructure owner to reclaim the environment.
On a shared node, rebooting to recover one GPU could interrupt unrelated
tests on other GPUs.

## Deployment assumptions

These are properties of the deployment discussed here. Other users of
the agent may have different constraints.

- A scheduler assigns a controller to one attempt. If the controller
  dies, the scheduler eventually ends the attempt and may submit the
  job to a fresh controller. Controllers do not resume failed attempts.
- A test can span several systems. Kubernetes pods are provisioned for
  the test. Separate infrastructure software manages the cluster and
  recovers unhealthy nodes. Cluster configuration can be influenced.
- The Go prototype supports standalone `workload run`. A Python plugin
  can invoke `workload exec` through an SDK. Some workloads intentionally
  run a tool for a fixed duration and then continue. Operations may run
  concurrently. The prototype uses nested Windows jobs. Its Linux
  behavior needs checking. The [repository example](adr/0055-workload-example.md)
  exercises a narrower workload.

## Proposed ownership

| Component | Responsibility | Failure handling |
| --- | --- | --- |
| Agent runner | Supervise one remote command and its descendants, enforce the command deadline and record the outcome | The agent reconciles retained evidence within the platform's capabilities |
| Agent | Provide command, file and log operations and report cleanup evidence | A surviving runner keeps supervising during agent replacement |
| `workload run` | Launch and supervise the plugin, contain the attempt and report structured evidence | The outer runner can clean up a remote attempt. Standalone execution needs its own recovery policy |
| `workload exec` | Bound one operation, capture output and verify cleanup independently of siblings | End the attempt unless another supervisor can establish cleanup |
| Test framework | Coordinate participants, deadlines, disconnects, evidence and verdicts | Finalize with unresolved participants if necessary |
| Scheduler and infrastructure owner | Allocate resources, detect controller loss, decide retries and reclaim environments | Withhold affected resources until they can safely be reassigned |

Keep workload protocols, controller leases, automatic job retries,
cluster management and hardware recovery out of the agent. A controller
heartbeat can disappear during a legitimate outage. A finite command
deadline still applies while the controller is unreachable. Set one for
every supervised workload.

## Agent investigations

### Windows runner loss and cleanup certainty

Executor death leaves the runner able to act. Runner death
removes that supervisor. The [Windows implementation](../internal/runner/tree_windows.go)
leaves jobs alive on last handle close to accommodate kept helpers.
The [runner loss tests](../acceptance/process_restart_test.go) exercise
continued execution after runner loss. Review PROC-5, PROC-6, PROC-11
and [ADR 0014](adr/0014-stopping-a-process.md) before changing this.

- Qualify `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE` for `leftover_children: stop`
  on Windows 10. Keep the job handle private. A duplicate delayed termination
  in the probe. Closing a handle does not by itself prove drain.
- Compare `PROC_THREAD_ATTRIBUTE_JOB_LIST` with suspended creation,
  assignment and resume. Kill the runner at each boundary. Look for
  suspended or uncontained processes and exercise nested jobs on Windows 10.
- Job queries can currently return zero members or an inactive result on
  error. The [supervisor](../internal/runner/supervise.go) can skip cleanup
  on a zero count. Inject query failures and race a member's exit with
  creation of its replacement. This race has not been reproduced. Check
  population independently of the diagnostic count.
- Evaluate reporting Windows cleanup separately from the exit outcome.
  Use [Linux cleanup semantics](adr/0052-linux-cgroup-recovery.md) as a
  reference. Distinguish confirmed drain, intentional release and
  uncertainty. Missing evidence gives no assurance. Determine what
  evidence could justify admitting new work after runner loss.

### Long-lived helpers

Prefer separate tracked commands for helpers so the framework retains
deadlines, output and stop authority. Inventory tools that daemonize
before considering any change to `keep`. Removing it would change PROC-11
and [ADR 0018](adr/0018-leftover-child-processes.md). A narrower option
is to request `stop` for all ordinary framework workloads.

### Linux and Kubernetes

Run the [existing containment probe](../internal/runner/containment_linux.go)
under the actual runtime, account and security profile. Test writable
cgroup v2 delegation, direct placement at creation, nested groups,
signaling, drain and removal. A successful outer probe cannot establish
that an inner launcher has the same permissions.

Compare delegated and ordinary pods. Retain [explicit selection](adr/0051-linux-command-containment.md)
and reject inadequate containment before starting a workload. Process
groups have no hierarchy. A tool placed in a separate group for an
operation timeout can escape an outer group stop. Pod disposal at the
end of a test cannot protect a sibling operation from a surviving tool
during the test.

Distinguish agent replacement inside a surviving container (REL-4)
from container or pod replacement. Check which runners, records and
artifacts survive each event. Keep environment identity separate from
boot and serving instance identity.

### Output and deadlines

The [full-state trials](experiments/2026-12-cgroup-full-state.md)
showed that recording an interruption and authorizing force can fail
independently. The [capture comparison](experiments/2026-12-capture-storage.md)
found that redirecting both tool streams to separate capacity preserved
client stops even when that capacity filled. We recommend keeping direct
capture for small diagnostics and managing bulk logs in the workload
executor. This is deployment guidance under the existing contract.

| Option | What it buys | Remaining problem |
| --- | --- | --- |
| Bound output at the source | The writer can identify omitted data and preserve a useful summary. | Concurrent jobs, retained files and helpers share capacity. An uncontrolled child can bypass a cooperative limit. |
| Separate workload logs | Keeps bulk writes away from control records using existing APIs. | Verify the backing storage. The framework must collect and retire logs and detect incomplete evidence. |
| Check space before launch | Can reject a job known to be too large. | A snapshot reserves nothing. A hard guarantee needs enforceable limits across all writers and a budget for history and metadata. |
| Cap capture through runner pipes | Could count dropped bytes and report write failures. | Stopping reads blocks writers. Closing the pipe can break kept helpers. Waiting for EOF can delay completion indefinitely. |
| Add a second agent-managed capture root | Could isolate output from arbitrary binaries without changing their launch contract. | Requires storage identity, unavailable-volume behavior, compatibility and coordinated removal across roots. |

For the workload executor, open a distinct log per operation and pass
the handles directly to each subprocess. Decide which diagnostics can
be omitted and keep required results out of the space that verbose
tools can exhaust. Report incomplete evidence even when the tool exits
zero. The [example](../examples/workload/remote.py) chooses default
capture. Moving only its events and artifact leaves both streams in
agent state. Discarding both can also hide executor startup failures.

Revisit an agent change if callers need storage protection for binaries
whose output they cannot redirect or bound. A second root would affect
more than [opening files](../internal/runner/command.go). The agent
[reconstructs paths from process history](../internal/process/process.go)
and [can treat a missing output file as empty](../internal/tracker/output.go).
A missing mount could hide evidence or direct new writes onto the wrong
volume. Preserve [offsets](adr/0028-output-by-offset.md) and define how
[history withdrawal](adr/0030-removing-processes.md) survives a crash
between updates to two filesystems. Recheck both platforms before
changing [ADR 0005](adr/0005-processes-write-output-directly-to-files.md)
or [ADR 0010](adr/0010-storage-layout.md).

Measure suspend and hibernation across a runner deadline on both target
operating systems before settling Q60. Keep the controller's overall
budget running through outages. Bound graceful termination, reconciliation
and evidence collection separately within the available budget.

## Workload executor and SDK

Give each supervisor a boundary it can terminate without killing itself.
Use the same workload path locally and remotely. The agent adds an outer
boundary when present. A standalone launcher cannot assume an agent will
recover abandoned work.

On Linux a transient user service is worth offering for standalone
attempts where available. In [five trials](experiments/2026-12-workload-supervision.md#standalone-launcher-loss)
it removed a new-session child after the main process died. Keep this
wrapper outside the agent execution path. A service manager starting
work elsewhere could bypass the agent's containment.

| Event | Proposed continuation rule |
| --- | --- |
| Tool exits and descendants are gone | Let the workload interpret the exit status |
| Requested duration expires | Treat expiry as the intended stop trigger. Check cleanup and report forced termination |
| Unexpected operation timeout | Allow workload policy to decide only after verified cleanup |
| Operation supervisor disappears or cleanup is uncertain | Abort unless another supervisor independently verifies cleanup |
| Plugin crashes | End the attempt and clean up the workload boundary |

Distinguish a maximum runtime from a requested duration in the SDK.
Early exit can violate a duration test even with exit code zero. Report
the stop reason, exit evidence, escalation and cleanup independently.
For trusted plugins, start with the SDK propagating an abnormal
`workload exec` exit as a fatal error. That is cooperative. A plugin can
ignore the error, and on Linux losing the creator of a cgroup does not
terminate its members. In the [nested timeout trials](experiments/2026-12-nested-timeouts.md)
the parent could drain a group it held from before launch. The plugin
requested recovery and an observer gated continuation. Require a
separate enforcement test before relying on that gate with plugins
that can ignore failures. Keep agent credentials out of plugins.

Compare the Go implementations before extracting a shared package.
Candidates include placement, signaling, forced termination and drain
verification. Keep agent recovery records, deadlines and verdict policy
with their owners. On Windows a shared-console break reached the sibling
in all six trials. Private consoles also isolated tools from the outer
break, so test cancellation forwarding. Include tools that delegate work to
an external service when defining what containment can cover.

## Framework and scheduler

- **Evidence.** Use a unique workspace and a single writer for a bounded
  record format in an append-only event file. Include attempt identity,
  sequence and a terminal record. Keep rotating diagnostics and large
  artifacts separate. Compare incremental reads with live following and
  validate the final evidence. [General log following](adr/0033-following-files.md)
  can miss a file created and removed between observations.
- **Lost replies.** Retain the immutable request, original instance ID
  and deadline within the living controller. Follow the [recovery rules](api.md#recover-a-lost-reply).
  Once execution authority expires, use reads only. A repeated submission
  could launch a command for the first time or again after record expiry.
- **Late first submission.** A controller timeout cannot recall bytes
  already in flight. Even an empty list and positive cleanup readiness
  leave that possibility open. Before conflicting reuse, prevent further
  submissions by the old controller and account for outstanding requests.
  For a disposable pod, verify reclamation with the infrastructure owner.
  On a persistent host a replacement instance rejects previously unaccepted
  starts bound to the old instance. Reconcile already accepted work separately.
- **Pending cleanup.** On a verified target, recheck only the original
  process and match its request ID. Stop at confirmation, intentional
  release, loss of identity or the reconciliation deadline. Leave missing
  or conflicting evidence unresolved. A later confirmation can establish
  drain without erasing an earlier execution or evidence failure.
- **Planned outages.** Apply [ADR 0056](adr/0056-expected-disconnects.md).
  Check authority over every affected resource before granting a transition.
  An idle controller cannot establish exclusive ownership of a shared node.
- **Distributed failure.** Stop new phases, request sibling shutdown and
  collect bounded diagnostics unless the scenario requires continued
  observation. Preserve the original failure and identify unreachable
  participants. Finalize without waiting indefinitely for acknowledgments.
- **Controller loss.** Keep live coordination in memory and preserve useful
  evidence externally. Verify that the scheduler can reclaim an attempt
  without a final controller message. Give retries fresh identities and
  workspaces. Check for interference through shared storage, network
  traffic and outstanding hardware actions before reassigning resources.

## Remaining qualification

1. On target Windows 10 machines, cover crashes before assignment and
   during shutdown. Decide whether closing the creation gap justifies
   maintaining a native launcher. Recheck the current tests that depend
   on survival after runner loss.
2. Run the real workload prototype standalone and through the agent.
   Compare the Go launchers before extracting shared code. Exercise
   intentional timeout, early exit, lost supervisors, concurrent siblings
   and inherited pipes. Repeat in the intended cluster with delegation.
3. Exercise real power transitions, repeated cleanup and connections
   that remain open without delivering data. Check that every wait is
   bounded, including evidence collection and user callbacks.
4. Lose a participant, then kill the controller during a separate run.
   Verify bounded finalization for the first case and independent
   scheduler recovery for the second. Keep an unrelated GPU allocation
   active on the same node to detect collateral disruption.

Use the results to decide which guarantees need a requirement change.
Record measurements separately before promoting any proposal to the
design or implementation plan.
