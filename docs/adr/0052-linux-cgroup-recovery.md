# 0052. Recover abandoned Linux command cgroups

- **Status:** accepted
- **Date:** 2026-12-22

## Context

[Runner loss on Ubuntu](../experiments/2026-12-linux-cgroup-recovery.md)
left a live command tree even without a recorded start. A failed kill
could leave a tree behind a finished outcome. Other children survive
intentionally under ADR 0018. The controller needs to know whether it
can prepare the next job, and an idle release switch must leave running
work alone (OPS-2). [ADR 0051](0051-linux-command-containment.md) governs
new launches. The [plan](../plan.md) tracks implementation.

## Decision

### Establish ownership before execution

For a Linux cgroup launch, require the runner lock and persist evidence
binding the process to the particular group before the command can run.
Fail the launch if this cannot be done. Keep that evidence independently
of removable process history. It must identify the original boot,
delegation and group instance even across a policy change. Validate
the evidence and the object being acted on. A PID, path, process ID or
the replacement agent's configuration alone cannot authorize cleanup.

The agent reconciles ownership at startup, on runner exit and
periodically even with process expiry disabled. Include inherited
runners, finished records and groups awaiting reclamation. Coordinate
with in-flight launches, removal and the final idle check. Never take
over a live runner's tree. Acquire the runner lock and reread the
records before deciding that a managed tree is abandoned (ADR 0029).
A verified reboot ends the old work. Never target a new boot's groups
using old evidence. If identity, liveness or the records needed to
authorize termination are uncertain, leave the work alone.

### Ownership records (Q51.4b)

Use one versioned file per outstanding group in `cgroups/<process-id>.json`
under the state location. Derive the leaf name from the process ID.
Use the actual kernel boot identity, original delegation path, device,
parent and leaf inode numbers. Verify cgroup v2 and the identities on
opened directories. Never follow a replacement through an unchecked path.
The developer override of reported boot identity grants no authority.

The runner publishes a synced `managed` record without overwriting an
existing one, using the descriptor for placement. Sync the directory.
Before execution mark the process directory with `cgroup.pending` so a
missing owner cannot look like successful cleanup. Publication failure
prevents execution. A published owner still counts if the runner died
before marking the process.

Only the agent transitions the record to `released`. Under the runner
lock check the request and the runner's final exit evidence, including
the exit code. A verdict alone cannot establish release. Sync the
transition before withdrawing history. Clear the pending marker before
discarding the owner after verified cleanup. Inspect outstanding groups
on startup, at runner exit and once a minute for housekeeping, independent
of expiry and the current launch policy. Never recreate process history
to collect a released group.

### Decide what must survive

- Preserve a recorded outcome. Without one, a lost runner means
  `interrupted` even if the start event is missing (REL-2). Never
  restart the command.
- A durable ordinary exit with `leftover_children: keep` releases the
  children from tracking. A late stop file does not reverse that
  decision (ADR 0031). A request alone grants no release. Loss before
  publication of the exit leaves verified work subject to cleanup.
- Persist the release before deletion or expiry can discard the exit
  evidence. Recover an interrupted handoff from that evidence. Once
  released, never signal those children. Reclaim the group after it
  empties, even if the process and its request ID are gone.
- For verified abandoned work apply the command's graceful stop and
  forced escalation rules. Respect zero grace and do not restart grace
  after escalation. Bound each attempt and verify the tree drained.
  Retry unresolved cleanup automatically. Remove empty groups from
  the leaves up. Failure to remove a known empty directory is a
  housekeeping problem.

### Recover verified abandoned work (Q51.4c)

Use a single agent coordinator. Wake it after local runner exit and
at startup. Check inherited runners about once a second while any
remain, even without client reads. Keep the minute sweep as a backstop.
Schedule each command separately so a long grace never delays another
command, startup or delivery of an outcome. Hold no lock across waits.
Request handlers and history withdrawal never send recovery signals.

Bind the owner to the held lock's device and inode and the effective
retention and grace settings at publication. A recreated lock cannot
prove absence, and a lost keep setting could put helpers at risk.
Before each action reacquire the existing runner lock, verify its
identity and reread the owner and records. Classify populated work as
released, subject to termination or uncertain. A coherent empty journal
can precede the start event even after execution. A missing or damaged
journal cannot authorize termination. Preserve evidence on uncertainty
and retry failures after one second, doubling to a minute at most.

Use the runner's signaling primitives on the verified group. A stop
timestamp cannot establish signal delivery. If no escalation is recorded,
allow one recovery grace, even if that repeats a graceful request.
After the graceful attempt, persist its same-boot monotonic deadline in
the managed owner so a replacement agent resumes the wait. A crash
before publication can repeat the attempt. Check for early drain during
grace. Zero grace or recorded escalation goes directly to force.
Persist force intent before forcing termination.
A runner's killed event also establishes escalation. Neither proves drain.
Check population independently and retry unresolved work. These progress
writes occur only during recovery.

### Report uncertainty and protect the next job

Report cleanup separately from the immutable command outcome for
cgroup-managed work. Distinguish confirmed completion, intentional
retention and unconfirmed cleanup. Later confirmation can resolve
uncertainty without rewriting the outcome. A bounded wait, a kill
attempt and a leftover count cannot establish completion.

While abandoned managed work might remain, protect the affected history
and request ID from deletion and expiry. Expose the condition to the
controller before workspace preparation. Refuse new execution without
reserving IDs. Preserve validation, retained repeats and conflicts,
diagnostics, file access and process management. Clear the refusal when
reconciliation establishes safety. Healthy concurrent commands do not
trigger it. Keep this recoverable condition separate from the startup
probe in ADR 0051.

Return busy for release switches with active runners, managed work or
uncertain liveness. Intentionally released children and confirmed empty
groups do not block a switch. Preserve the ability to reclaim them
across supported upgrades and rollbacks (ADR 0013).

## Alternatives considered

- **Operator cleanup or controller-only checks.** Every controller would
  need to discover abandoned work from earlier jobs, including history
  another client might have deleted.
- **An extra supervisor or service per command.** Adds another failure
  and deployment boundary to recover. Recovery can wait for the agent
  to return.
- **Store ownership only with process history.** Deletion would have to
  wait for intentionally long-lived helpers or abandon their groups.
- **Kill every survivor or preserve every keep request.** One destroys
  released helpers. The other can leave the original test running.
- **Replace the process outcome with a cleanup error.** Loses evidence
  such as the command's exit code or the reason for a stop.

## Consequences

If both agent and runner disappear, recovery waits for the next agent.
Unverifiable ownership can require operator repair. The independent
record needs a compatibility policy before deployment. Deletion returns
409 `cleanup_unconfirmed` while withdrawal is unsafe. Reporting and
admission fields remain for Q51.4d.
The Linux policy adds no claim of equivalent recovery for process
groups or Windows jobs.
