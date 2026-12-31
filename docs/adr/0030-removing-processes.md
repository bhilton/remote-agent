# 0030. Processes are removed on request, and by age as a backstop

- **Status:** accepted
- **Date:** 2026-12-07

## Context
The records and the captured output of a process stay on disk after it has
finished, so that a client can read them after any failure. Something must
remove them. OPS-6 says that the client normally asks for it and that a
configurable age limit is the backstop. The clock of a SUT cannot be trusted
([ADR 0023](0023-boot-identity-and-boot-mode.md)).

## Decision
**On request.** `DELETE /v1/processes/{id}` removes the process directory and
is answered with status 204. The process is unknown afterwards, and its
`request_id` is available for new work ([ADR 0027](0027-start-requests.md)).

**Protected records.** Expiry skips records protected during request
index recovery. Refuse deletion with 409 `process_record_unresolved`
before loading such a record (ADR 0027). For an otherwise readable
unfinished process return 409 `process_not_finished`. The client stops
the process, waits for it and then removes it.

**Linux cgroup recovery.** Preserve the process and request ID while
abandoned work may remain, including during age expiry. Once intentional
release is recorded independently, normal removal can proceed even if
released children still live ([ADR 0052](0052-linux-cgroup-recovery.md)).

**In one step.** The directory is renamed to `<id>.removing` and removed
after that. Such a name is no process ID. A reader finds the whole process or
none of it. A removal that is cut short is finished when the agent starts and
with every later check of the age limit.

The rename is the removal. From that step on the process is unknown and its
`request_id` is free, and the request is answered with status 204. When the
directory cannot be removed afterwards, the agent logs a warning and what is
left is removed with a later check of the age limit. A start request that
arrives during a removal finds the `request_id` with its process or free,
never in between.

The outcome can be visible before the runner exits. Removal allows up
to five seconds for the agent to finish handling its runner's exit and
up to five more for the runner lock to become free. These waits reduce
races with open files. Even after a timeout, removal attempts withdrawal
subject to the Linux ownership check above.

**By age.** `processes.max_age_seconds` in the configuration file is the age
limit. The default is 30 days, and 0 turns the limit off. A finished process
is removed once the system clock is further past its `finished_at` than the
limit. The agent checks at start, before it serves, and then at intervals of
a tenth of the limit, at least one second and at most one hour.

A process that has not finished has no age and is never removed.

## Alternatives considered
- **A removal that stops the process first.** One request instead of three,
  but it would take as long as the grace period, could fail halfway, and
  makes it easy to remove evidence of a process that was still wanted.
- **Age by a clock that does not jump.** Such clocks start again at every
  boot, and the age limit is counted in days.
- **Age from the modification time of the files.** It is the same clock, and
  it changes when state is copied or restored.
- **A limit on the disk space used.** It decides by size which evidence to
  drop, which needs a policy that nobody has asked for.
- **No default limit.** A deployment whose client never removes anything
  would fill the disk.

## Consequences
- A client that wants to keep evidence longer than 30 days fetches it or
  raises the limit.
- A clock that jumps forward makes the agent remove processes early. A clock
  that is set back keeps them longer. A deployment whose clock cannot be
  trusted sets the limit to 0 and relies on the client.
- On Windows a directory cannot be renamed while any program has a file in
  it open. A leftover program that was kept (ADR 0018) and still writes to
  the captured output is such a program. The removal then fails with status
  500 and changes nothing, and can be repeated.
- The agent does not notice a reimage or a cleared state location; the
  remote system clears state when it wants a clean start (OPS-6).
