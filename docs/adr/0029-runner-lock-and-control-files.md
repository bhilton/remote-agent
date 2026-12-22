# 0029. A runner is known to be alive by a lock, and is asked to act through files

- **Status:** accepted
- **Date:** 2026-12-07

## Context
The agent keeps no process state in memory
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
**The runner lock.** Every process directory has a file `runner.lock`. The
runner takes an exclusive lock on it before it does anything else and holds
it until it exits. The lock is an operating system file lock (`flock` on
Linux and macOS, `LockFileEx` on Windows). The operating system gives it up
when the runner ends, however it ends, and it cannot outlast a restart of the
system.

- An agent that cannot get the lock knows that the runner is alive.
- An agent that gets the lock knows that there is no runner. It writes
  `verdict.json` while it holds the lock, and then gives the lock up.
- A runner that gets the lock looks for `verdict.json` first. If there is
  one, it exits without starting the command.

So a process never both has an outcome from the agent and a command that
starts afterwards.

**When the agent looks.** At start, for every process without an outcome.
After that, whenever it reads a process without an outcome that it did not
start itself. For a process it started, it waits for the runner process, as
before. An answer of the API that says "not finished" therefore means that
the runner was alive when the answer was made.

If a full volume prevents creating the lock file, or the agent has
the lock but cannot save the verdict, the request fails (ADR 0012).
Returning the old state could leave callers waiting indefinitely for
an absent runner. Keep
the request ID reserved and retry settlement from disk on a later read
or restart. A background failure does not prevent other work.

**The outcome without a runner.**

| Found | Outcome | `interrupt_reason` |
|---|---|---|
| The recorded and current boot identities are both nonempty and differ ([ADR 0023](0023-boot-identity-and-boot-mode.md)) | `interrupted` | `reboot` |
| Same or unavailable boot identity, with or without a start on record | `interrupted` | `runner_lost` |

A lost runner is the same outcome whether or not a start is on record. The
runner starts the command first and records the start second, so a runner
that is ended between the two leaves a process that reads as `accepted` and
whose command ran. `start_failed` promises a client that the command did not
run, and the agent cannot know that from a missing record. For a process
without a start on record the explanation says the command may have run
and points to `runner.log`. A full volume can prevent both journal entries
even when the command ran to completion. `start_failed` is recorded
by a runner that tried to start the command and could not, and by the agent
when it could not start the runner itself
([ADR 0027](0027-start-requests.md)): in both it is certain that the command
did not run.

The agent gives the same outcome to a process it started itself when the
runner ends without recording one.

`interrupt_reason` is a field of the process in the API, so that a client
does not have to read the explanation meant for people.

**A living runner is believed.** When the runner holds the lock but the boot
identity has changed, the process is kept and the agent logs a warning. A
runner cannot outlive a restart of the system, so the identity is what is
wrong.

**No locks.** Linux cgroup recovery requires exclusive ownership
(ADR 0052). Refuse a cgroup launch if the runner cannot acquire its lock.
For other mechanisms on a file system without locks the runner logs the
failure and runs its process. The agent cannot tell whether the runner
lives, logs a warning once and leaves such processes as they are.

**Asking the runner to act.** The agent writes one file per request into the
`control` directory of the process, complete under a temporary name and then
renamed. A stop request is `control/stop.json` and holds the time of the
request. The first request stands. The runner looks for the file four times a
second, and keeps doing so: log following brought no file notifications
([ADR 0033](0033-following-files.md)).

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
- No operating system specific code reads another process, and no privilege
  is needed.
- The state location must be on a file system with locks. Local file systems
  have them. This matches [ADR 0010](0010-storage-layout.md), which keeps
  state on a local volume.
- A stop begins up to a quarter of a second after the request. Each runner
  wakes four times a second to look, until M3.
- Reading a process that an earlier agent started costs one attempt to take a
  lock.
- An agent that is restarted in the moment between accepting a process and
  its runner taking the lock finds no runner. The process finishes as
  `interrupted` with `runner_lost`, and the runner, when it gets to work,
  does not start the command. The command did not run in this case, but the
  agent cannot tell the case from a runner that was ended after it started
  the command. A missing start is insufficient evidence to replay work.
- A finished process can for a moment still have a runner: one that is on its
  way out, or one that has yet to find the agent's verdict. Removal waits for
  the lock to be free and moves the directory away before it removes it
  ([ADR 0030](0030-removing-processes.md)).
- After a Windows shutdown with fast startup the boot identity is unchanged,
  so the reason is `runner_lost` (ADR 0023).
