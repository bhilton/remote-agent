# Integrating a test framework

**Give each command an owner that can outlive it.** Keep the assignment
and submission details in the framework parent. Use the agent to
supervise a whole command. Give a workload executor responsibility for
individual tools when the workload needs to continue after stopping one.

This guide applies the [agent contract](api.md) to two integration paths.
The [Python client](../python/README.md#install) ships with the agent.
Build the example [executor and SDK](workload-reference.md) from source. The [gap analysis](framework-gaps.md) separates
tested cases from proposed follow-up work.

## Choose the command boundary

| Need | What to submit | Who decides when to stop |
| --- | --- | --- |
| Run a script or binary | One script or argument vector | The controller bounds the command. The runner enforces its remote timeout. |
| Run a monitor beside a test | Separate monitor and foreground commands | The parent keeps both IDs and stops the monitor even if the test fails. |
| Start a server for a host client | One server command, with the client in a host worker | The surviving parent can stop the server after worker loss. |
| Run a plugin with concurrent tools | Separate `workload prepare` and `workload run` commands | The controller bounds each phase. The executor bounds each tool locally. |

Keep the default `leftover_children: stop`. If a helper must live for
the whole phase, let the phase own it. If it must outlive the phase,
give it a separately tracked command and an explicit shutdown path.
The reference executor requires every individual operation to drain.

## Before submitting

1. **Reserve the resources.** The scheduler assigns the target and the
   parent coordinates siblings. Verify the assignment independently.
   Every authenticated client has the agent account's authority and the
   Python client checks the issuing CA without matching the hostname.
   Keep credentials with the framework. Use a fresh, exclusive attempt
   directory and [check storage](operations.md#manage-storage-and-retention)
   before staging inputs.
2. **Inspect the target.** Check the pinned release, OS, architecture,
   boot mode and identity, serving instance, containment, request index
   and cleanup readiness. See [target inspection](../python/README.md#inspect-a-target).
   Readiness describes admission conditions at inspection time. It cannot
   reserve the machine or establish application readiness.
3. **Budget the attempt.** Set a monotonic deadline before submission.
   Reserve time for stop, reconciliation and final collection. Give each
   command a finite `timeout_seconds` in case the controller disappears.
   This timer starts on the runner at command launch. Allow for grace
   and cleanup afterward. Neither a wait returning `running` nor a socket
   timeout resets the budget. See the [quiet command trial](experiments/2027-01-quiet-clock.md).
4. **Save identity outside the worker.** Retain assignment, boot and
   release, workspace, expected evidence, deadline and exact request
   inputs including a fresh `request_id` and the original
   `expected_instance_id`. Protect sensitive inputs. Submit once and
   save the returned process ID before waiting. For long work omit
   `wait_seconds` on submission. The [worker handoff](../python/README.md#preserve-command-identity)
   must happen in the parent if losing the worker would lose these facts.
   The examples can generate IDs internally and may never return them
   after worker loss.

Use [bounded completion waits](experiments/2027-01-controller-waits.md)
for quiet commands. For short commands with small output, request
`include_output=True` with a short submission wait if the ID can wait,
or use it on the waiting GET after handing off the ID. If unfinished,
keep waiting on that ID within the original budget. Follow stdout when
early output is useful.

Keep large diagnostics on separate storage. Use `discard` for streams
you do not need. [Full state storage](experiments/2026-12-workload-supervision.md#full-state-during-a-client-stop)
blocked a client stop even though the runner enforced its timeout.
A full disk can also prevent recording the outcome.

## Run a prepared workload

The [reference driver](../examples/workload/prepared.py) deploys one
trusted Go executable. Give prepare a manifest URL and an independently
trusted SHA-256 digest. Prepare installs pinned dependencies, including
uv and Python, and writes readiness evidence after installer cleanup.
Run uses the prepared files without installing dependencies.

**Decide whether to start run in the parent.** Require a matching
`finished` prepare record with `exited`, code zero, zero
`leftover_children_stopped`, no observed stop, no controller expiry or supervision error,
passing evidence for this attempt and verified drain. The leftover count
is best effort and cannot prove cleanup. Check local cancellation
in the same decision and reinspect the same instance before submitting
run with a different request ID. A ready file alone survived a failed
[preparation trial](experiments/2026-12-workload-framework.md#results).

| Owner during run | Responsibility on failure |
| --- | --- |
| Plugin and [Python SDK](../examples/workload/reference/workload_sdk.py) | Use a unique operation ID and bounded wait for each local `workload exec`. Validate its result. Stop admitting calls on lost supervision or missing cleanup proof. |
| Go `workload exec` | Place one tool tree in its own boundary at creation, enforce the limit and verify drain before publishing a result. A successful supervisor can report a failed tool. |
| Go `workload run` | Own the plugin and all exec supervisors. On plugin failure drain the whole attempt, including siblings. |
| Agent runner or standalone outer owner | Contain the phase if the executor dies. Standalone use needs an independent owner too. |

For example, the [sample plugin](../examples/workload/reference/plugin.py)
runs A for a requested duration while B serves requests. It starts C
only after A's successful duration result and fresh replies from B and
its child without stop markers. In timeout mode the same check rejects a timed-out A.
A [diagnostic variant](experiments/2027-01-recoverable-timeout.md)
ran C after a validated timeout with confirmed cleanup and still failed
the attempt. Treat loss of the supervisor or result as a reason to stop
launching tools. See [ADR 0057](adr/0057-workload-reference.md).

## Recover control

| Observation | Parent action |
| --- | --- |
| Worker died or start reply was lost | Recheck assignment and environment. With a process ID, read it and check the saved request ID. Otherwise scan **all** unfiltered pages (try `limit=1000` for large histories), including empty pages with continuations. Require a unique match and check visible command fields. |
| No reliable match, incomplete index or recovery cutoff reached | Keep execution unresolved. A pending POST can still arrive. Withhold conflicting work and withdraw the assignment if unresolved. |
| Agent replaced on the same boot | The runner may still be active. Reconcile the original process. Preserve the original request binding. The prepared driver withholds a new phase after an instance change. |
| Controller deadline expires | Preserve expiry. Request stop for an identified command, including one recovered during reconciliation. Wait for the terminal record within budget. An acknowledgment can still say `running`. |
| Runner lost or device rebooted | Inspect retained history. Preserve recorded outcomes. Treat `interrupted` as uncertain execution and verify cleanup independently. Any continuation after reboot needs new authorization. |
| Whole controller lost | The remote deadline remains the backstop. In a scheduler that starts fresh controllers, end the old attempt and account for its effects before authorizing another on the same resources. |

Use [read-only recovery](api.md#recover-a-lost-reply) when launch permission
has expired. A scan cannot verify the entire request body or exclude a
[late start](experiments/2026-12-workload-supervision.md#a-start-still-in-flight).
The reference path never replays a submission. Stopping an identified
command is a separate action.

For a [planned outage](workload-events.md#planned-disconnects), reserve
the device against siblings and register the allowance **before** sending
the matching grant. Include delivery in the allowance. A lost write reply
can mean the grant arrived. Retain each decision against replay. Resume
monitoring at verified return or expiry, whichever comes first. Keep
admission blocked until verified recovery or withdrawal. Require transition
evidence and the same boot after sleep, a changed boot after reboot.
The example makes one decision per attempt. A [separate trial](experiments/2027-01-repeated-disconnect.md)
exercised two simulated transitions.

## Collect evidence without blocking stop

Use one synchronous client per worker process and one reader per stream.
Keep control independent of callbacks, downloads and live readers.
A worker that cannot return may need an [external watchdog](experiments/2027-01-stalled-evidence.md).
Killing it does not stop remote work.

| Evidence | Collection rule |
| --- | --- |
| [Live logs and callbacks](experiments/2027-01-evidence-recovery.md) | Commit complete batches with their cursor and partial record bytes by file identity. Preserve gaps across rotation or overflow. Drain after exit. Reconcile callback effects by attempt and sequence before replay. |
| [Background monitor](experiments/2027-01-background-monitor.md) | Wait for exit and validate the final CSV against the producer's rules. A zero exit can lack the final row. A complete row can precede escalation. |
| [Background server](experiments/2027-01-background-server.md) | Require a fresh response from the intended invocation. A listening socket can still be warming. Keep cleanup possible through the agent even when application requests time out. |
| [Artifacts](experiments/2027-01-artifact-collection.md) | Group stable small logs in a selected archive. Drain HTTP and check the required inventory. Restart failed archives from zero. Fetch locked reports separately. Resume stable dumps from saved bytes and verify the whole file against the expected generation. |

## Decide whether to reuse the target

Record the command outcome and stop, controller expiry, workload verdict,
evidence completeness, cleanup and device disposition separately. For
example, a failed test can leave a healthy machine. An empty process tree
cannot prove that a driver recovered or external work ended.

- **Linux.** Require delegated cgroup v2 for the reference path. Recheck
  `unconfirmed` cleanup on the same finished command within the original
  reconciliation budget. Require `confirmed`. A `released` group may
  still have kept members. An explicit process group can miss descendants
  that change sessions. See [matched cleanup](experiments/2027-01-matched-phase.md).
- **Windows.** The [runner assigns the job at creation](experiments/2027-01-atomic-windows-job.md#runner-verification).
  Default stop enables kill on last handle close. The API omits cleanup.
  Only the reference executor's success contract and matching evidence
  let that driver infer drain. After owner loss require independent proof
  or withdraw the allocation.
- **Either platform.** Keep the first finished outcome and any stop seen
  on a timely matching cleanup read. Under [Q103](adr/0055-workload-example.md#stops-during-cleanup-q103)
  the event example can accept an otherwise passing natural exit with a
  recorded stop. The prepared driver vetoes either phase on any observed
  stop. A final read cannot exclude a stop still in flight.

Keep records and workspaces until recovery and collection finish. If
cleanup or device health is uncertain, [hold the assignment](operations.md#before-you-repair-or-retry)
for independent verification or infrastructure recovery. Executor death
alone does not require a reboot.
