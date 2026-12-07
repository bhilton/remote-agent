# 0014. How a process is stopped

- **Status:** proposed
- **Date:** 2026-12-06

## Context
An interrupt or a passed deadline asks the process to stop gracefully, then
force-kills the whole process tree after a per-process grace period (PROC-5,
PROC-6). Linux has termination signals. Windows has no single equivalent.

## Decision
The runner carries out the stop.

**Keeping track of the tree.** On Linux the runner starts the process in its
own process group (and a control group where available). On Windows the runner
places it in a job object.

**Graceful stop request.**
- Linux and macOS: `SIGTERM` to the process group.
- Windows: a console break event to the process's group, and a close message
  to the top-level windows owned by processes in the job. Console programs
  react to the first, GUI programs to the second.

**Forced kill after the grace period.**
- Linux and macOS: `SIGKILL` to the process group or control group.
- Windows: terminate the job object.

A grace period of zero skips the graceful request.

## Alternatives considered
- **Forced kill only on Windows.** Simple, but a test gets no chance to flush
  logs or release hardware.

## Consequences
- The process record says whether the process stopped within the grace period
  or had to be killed.
- Many programs ignore one or both Windows requests and will always be killed
  after the grace period.
- The Windows behavior needs a prototype, in particular sending a break event
  from a runner that was itself started without a visible console, and how
  the command interpreter reacts to a break event while it runs a script file.
