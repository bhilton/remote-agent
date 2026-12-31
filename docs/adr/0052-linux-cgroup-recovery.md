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
transition before withdrawing history. Persist the disposition with
retained history before discarding the owner. Inspect outstanding groups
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

### Report cleanup with retained history (Q51.4d.1)

Return `cleanup` on finished processes with Linux command group ownership.
Use `unconfirmed` until the agent verifies drain or commits release.
Return `confirmed` after drain or a verified reboot. Keep `released`
once children have been intentionally released, including after they
exit. A keep request with no surviving children can end in `confirmed`.
Omit the field on unfinished processes and when there is no evidence of
group ownership. Absence never establishes safety. Reads and waits
report the current disposition without waiting for cleanup.

Atomically rename the empty `cgroup.pending` marker to `cgroup.confirmed`
or `cgroup.released` and sync the process directory. Commit independent
release first. Retry interrupted transitions, including publication of
an owner before its marker. Never recreate withdrawn history. Conflicting
or unreadable evidence cannot establish a successful transition.
Read pending evidence before terminal markers so concurrent retirement
cannot make ownership disappear from a response. Only empty regular
files are valid markers. A retry after rename must still sync the
directory before retiring the owner or allowing history withdrawal.
A terminal marker lives only as long as the process history. This keeps
finished commands out of the outstanding registry without writing a
separate JSON record or changing the command outcome.

Distinguish the disposition from the next retry time and from errors.
Scheduled escalation is unconfirmed even if scheduling succeeded.
A bounded wait, a kill attempt and a leftover count cannot establish
completion. Reclaiming a verified empty directory can wait.

### Protect the next job (Q51.4d.2)

Report `process_cleanup_ready` dynamically on `GET /v1/agent`. Check
outstanding work again at admission, including launches in progress
and inherited runners. A background observation can miss a runner
that disappeared since the last check. After the existing request
index, instance and containment checks, return 503 `cleanup_unconfirmed` if
abandoned work might remain.

Use one read-only assessment for status and admission. Track candidates
from startup history, outstanding owners and launches before the runner
can publish. Include inherited runners and pending markers without owners.
Keep coverage through runner loss and handoff. Retry incomplete discovery.
Check fresh evidence for this set without rescanning completed history.
Neither a queued recovery nor local bookkeeping proves liveness. Distinguish
agent-held locks from a live runner holding the original lock.

A visible release rename can precede a failed directory sync. For
populated helpers require evidence of the completed handoff, such as
the release marker written after sync or authorized history withdrawal.

A healthy launch or live unfinished runner permits concurrent work.
After completion or loss require verified absence, drain, a different
boot or durable release. A populated terminal group blocks even while
its runner exits. Unknown ownership, inventory or liveness blocks when
work could remain. Apply this even after switching to process groups.
A verified empty group permits work while marker publication or directory
removal is pending. [Completion measurements](../experiments/2026-12-linux-cgroup-cleanup.md)
show why treating every unconfirmed response as a refusal would disrupt
ordinary sequential commands. Never signal, reconcile or wait for grace
in a readiness check. Log transitions with the blocking reason and process
ID when known. Status remains available with HTTP 200.

[Concurrent removal](../experiments/2026-12-cgroup-startup.md) can invalidate
`cgroup.events` while the group directory is still visible. Only for
`ENODEV` or `ENOENT` opening or reading that file in a verified group,
repeat inspection immediately and then at 1 ms intervals. Share one
10 ms deadline across the assessment starting with the first delayed
retry, since admission holds locks across all candidates. Repeat the
read-only assessment of that owner so a runner that finished during the
wait cannot appear live from an earlier lock check. Verify the
original delegation and group identity on every inspection. Only absence
of the group under the verified parent proves removal. Apply the normal
rules to readable population. Unresolved errors block execution.

While abandoned managed work might remain, protect the affected history
and request ID from deletion and expiry. Expose the condition to the
controller before workspace preparation. Refuse new execution without
reserving IDs. Preserve validation, retained repeats and conflicts,
diagnostics, file access and process management. Clear the refusal when
reconciliation establishes safety. Healthy concurrent commands do not
trigger it. Keep this recoverable condition separate from the startup
probe in ADR 0051.

For [planned release switches](0013-self-update.md), return busy with
active runners, managed work or uncertain liveness. Intentionally
released children and confirmed empty groups do not block a switch.
Preserve the ability to reclaim their groups across supported upgrades
and rollbacks.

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
Unverifiable ownership can require operator repair. The
[deployment gate](../state-compatibility.md#linux-cgroup-ownership)
requires verifying compatibility of ownership records. Deletion returns
409 `cleanup_unconfirmed` while withdrawal is unsafe.
A status observation cannot reserve a future start.
Runner loss immediately after a check is possible.
The Linux policy adds no claim of equivalent recovery for process
groups or Windows jobs.
