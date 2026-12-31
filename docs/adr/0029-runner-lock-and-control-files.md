# 0029. A runner is known to be alive by a lock, and is asked to act through files

- **Status:** accepted
- **Date:** 2026-12-07

## Context
Disk records establish process history
([ADR 0009](0009-per-process-runner.md)). An agent that starts, or that reads
a process it did not start itself, must find out whether a process without an
outcome still has its runner. If it has none, nothing will ever record an
outcome, and the agent must give the process one
([ADR 0003](0003-single-process-no-resume.md)).

The draft architecture identified the runner by its process ID and start
time. That has gaps:
- Reading the start time of another process is different on every operating
  system, and a standard user cannot always read it (PRIV-1).
- Between the start of a runner and its first record there is nothing to
  compare with.
- It cannot stop a runner that is slow to start from running the command
  after the agent has already reported the process as finished.

The agent also needs to ask a runner to stop its process. The request must
reach a runner that an earlier agent started.

## Decision
**The runner lock.** The runner tries to take an exclusive lock
on `runner.lock` in its process directory before doing any work. It holds
the lock through outcome publication (`flock` on Linux and macOS,
`LockFileEx` on Windows). The operating system gives it up
when the runner ends, however it ends, and it cannot outlast a restart of the
system.

- A busy lock indicates a live runner once the agent excludes its own
  lock holders ([ADR 0052](0052-linux-cgroup-recovery.md)).
- An agent that acquires the lock rereads the process. The runner may
  have published an outcome since the first read. If the process still
  lacks an outcome, the agent writes `verdict.json` under the lock.
- A runner that gets the lock looks for `verdict.json` first. If there is
  one, it exits without starting the command.

This ordering prevents a delayed runner that acquires the lock from
starting a command after the agent has published a verdict.

**When the agent looks.** At start, for every process without an outcome.
After that, whenever it reads a process without an outcome that it did not
start itself. For a process it started, the agent waits for its runner
to exit. An unfinished response alone cannot prove the command is running.

If a full volume prevents creating the lock file, or the agent has
the lock but cannot save the verdict, the request fails (ADR 0012).
Returning the old state could leave callers waiting indefinitely for
an absent runner. Keep the request ID reserved and retry settlement
from disk on a later read or restart.

**The outcome without a runner.**

| Found | Outcome | `interrupt_reason` |
|---|---|---|
| The recorded and current boot identities are both nonempty and differ ([ADR 0023](0023-boot-identity-and-boot-mode.md)) | `interrupted` | `reboot` |
| Same or unavailable boot identity, with or without a start on record | `interrupted` | `runner_lost` |

A missing start cannot establish that the command never ran. The runner
starts the command before recording the start. If it dies in between,
the process still reads as `accepted`. A full volume can prevent both
journal entries even when the command ran to completion. For
`runner_lost` without a recorded start, the explanation says the command
may have run and points to `runner.log`.

The agent also reports `interrupted` when a runner it started exits
without recording an outcome. Reserve `start_failed` for known failures
to launch the runner or command ([ADR 0027](0027-start-requests.md)).

`interrupt_reason` is a field of the process in the API, so that a client
does not have to read the explanation meant for people.

**A living runner is believed.** When the runner holds the lock but the boot
identity has changed, the process is kept and the agent logs a warning. A
runner cannot outlive a restart of the system, so the identity is what is
wrong.

**Lock failures.** The serving agent must first acquire the separate
[agent lock](0049-state-ownership.md) or refuse startup. A process lock
can still fail. Linux cgroup launches require the runner lock (ADR 0052).
Other runners log a lock failure and proceed. If the agent cannot check
a runner lock during a read for reasons other than a full disk, it warns
once and leaves the process unsettled.

**Asking the runner to act.** The agent writes one file per request into the
`control` directory of the process, complete under a temporary name and then
renamed. On Windows, readers share delete access because the
[new name can be visible](../experiments/2026-12-stop-publication.md)
while the rename handle is still open.

The first request stands. `control/stop.json` records its time. The
runner checks before launch and polls every 250 ms while supervising
the command.
After natural exit it ignores stops and deadlines during leftover cleanup
([ADR 0031](0031-stop-deadline-and-leftover-contract.md)).

## Alternatives considered
- **Process ID and start time.** See the gaps above.
- **A socket or pipe between agent and runner.** It tells at once that the
  runner is gone and carries requests without polling. It needs a different
  mechanism on each operating system, an address that a later agent can find,
  and a protocol between versions of the binary. Files give the last two for
  free.
- **A heartbeat file that the runner rewrites.** It needs a timeout, which is
  either slow to notice a lost runner or wrong when the machine stalls, and it
  writes to the disk for as long as the process runs.
- **Giving outcomes only at agent start.** A runner that is lost later would
  leave its process unfinished for a client that waits, until the next agent
  restart.

## Consequences
- Checking runner liveness requires no privilege to inspect other
  processes. Use local storage with working locks (ADR 0010).
- Polling adds up to one interval under normal conditions before the
  runner notices a stop ([ADR 0033](0033-following-files.md)).
- Reading an unfinished process from an earlier agent requires a lock
  attempt.
- An agent that is restarted in the moment between accepting a process and
  its runner taking the lock finds no runner. The process finishes as
  `interrupted` with `runner_lost`, and the runner, when it gets to work,
  does not start the command. The command did not run in this case, but the
  agent cannot tell the case from a runner that was ended after it started
  the command. A missing start is insufficient evidence to replay work.
- A finished process can for a moment still have a runner: one that is on its
  way out, or one that has yet to find the agent's verdict. Removal allows
  time for the runner to release the lock before withdrawal
  ([ADR 0030](0030-removing-processes.md)).
- Windows fast startup preserves boot identity. If the runner is lost
  without a recorded outcome, the reason is `runner_lost` (ADR 0023).
