# 0018. Leftover child processes are stopped by default

- **Status:** accepted
- **Date:** 2026-12-06

## Context
A command, especially a script (ADR 0017), can start other processes and exit
while they are still running. On a test machine these leftovers hold files,
devices and ports, and can disturb the next test. Some commands leave a
process behind on purpose.

## Decision
- The runner uses the same containment boundary for leftover cleanup as
  for client stop and deadline (ADR 0014, [ADR 0051](0051-linux-command-containment.md)).
- On ordinary exit, stop leftovers by default. Request graceful shutdown
  only for positive grace. Force remaining processes when grace expires.
- Wait for the tree to drain within the bound in ADR 0014. Preserve the
  command's own exit code. For Linux cgroups report cleanup certainty
  separately from the final outcome (ADR 0052).
- The runner counts leftovers before stopping them. This count alone
  cannot confirm that the tree drained.
- A start request may set `leftover_children` to `keep`. The runner then
  leaves them running and stops tracking them. This applies only on
  ordinary exit. A stop or deadline while the command runs still ends
  the tracked tree. Reclaim a retained cgroup only after it empties.

## Alternatives considered
- **Always leave them.** Matches what a plain shell does, but lets one test
  contaminate the next and hides the problem.
- **Always stop them.** No way to start a helper that is meant to stay.

## Consequences
- With process-group tracking, a finished command can have surviving
  children outside the group even when the client requested cleanup.
  Those children are absent from the leftover count.
- Cleanup can delay completion through the grace period and the wait
  after force ([ADR 0014](0014-stopping-a-process.md)).
- A setup command that starts a helper and exits must ask for `keep`, or start
  the helper as its own tracked process.
- Tracking has limits. On Windows, a job object holds every descendant, but
  not processes started through a service, the task scheduler or similar. On
  Linux, changing groups or sessions does not escape a private cgroup.
  If the selected cgroup cannot be established, refuse execution. Never
  fall back to a process group.
