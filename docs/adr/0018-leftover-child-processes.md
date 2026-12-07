# 0018. Leftover child processes are stopped by default

- **Status:** accepted
- **Date:** 2026-12-06

## Context
A command, especially a script (ADR 0017), can start other processes and exit
while they are still running. On a test machine these leftovers hold files,
devices and ports, and can disturb the next test. Some commands leave a
process behind on purpose.

## Decision
- The runner always tracks the whole process tree of a command. It needs to
  for stopping anyway (ADR 0014).
- When the command exits, the runner stops whatever is left of the tree: a
  graceful request, then a forced kill after the process's grace period.
- The process is reported as finished once the tree is gone. Its exit code is
  that of the command itself.
- The record says how many leftover processes were stopped.
- A start request may set `leftover_children` to `keep`. The runner then
  leaves them running and stops tracking them.

## Alternatives considered
- **Always leave them.** Matches what a plain shell does, but lets one test
  contaminate the next and hides the problem.
- **Always stop them.** No way to start a helper that is meant to stay.

## Consequences
- "Finished" means nothing from that command is still running, unless the
  client asked otherwise.
- With no leftovers, which is the usual case, nothing is delayed. With
  leftovers, the finished report can be delayed by up to the grace period.
- A setup command that starts a helper and exits must ask for `keep`, or start
  the helper as its own tracked process.
- Tracking has limits. On Windows, a job object holds every descendant, but
  not processes started through a service, the task scheduler or similar. On
  Linux, a control group holds every descendant but needs the privileges to
  create one; without it the runner falls back to the process group, which a
  process can leave. Processes that escape tracking are not stopped.
