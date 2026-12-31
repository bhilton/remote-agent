# 0004. Evidence is best-effort capture on local disk

- **Status:** accepted
- **Date:** 2026-12-06

## Context
REL-1 asks the agent to preserve as much evidence as possible when the SUT
hangs or reboots. Stronger guarantees cost performance (PERF-1).

## Decision
The runner synchronously flushes each process journal event, including
the final outcome. A controller may reboot the machine immediately after
completion. Reducing the chance of losing that outcome takes priority
over the one-second target when storage stalls ([ADR 0016](0016-waiting-for-completion.md)).

A reader can see a complete event before the flush returns, and the
flush itself can fail. Seeing an outcome does not establish that it
will survive power loss. After reboot preserve a surviving final
outcome. If the runner is gone without one, report
interruption ([ADR 0003](0003-single-process-no-resume.md)).

The runner uses one open journal throughout command execution. When a
[short write](../experiments/2026-12-journal-boundaries.md) leaves a
partial line, prefix the next append with `!\n` in the same write.
This isolates the fragment so a later outcome remains readable.
A newline alone could make an unterminated JSON object eligible to
authorize [Linux cgroup recovery](0052-linux-cgroup-recovery.md). The
initial `!` keeps the damaged line invalid even if only that byte lands.
A failed flush alone does not change the record boundary.

An ordinary reader can see a complete JSON object before its newline
arrives. If the write stops there, isolating the fragment can cause
previously visible metadata, such as the PID and start time, to disappear.
The runner never resumes writing a damaged journal after reopening it.

Captured output and diagnostic logs are best effort. Forcing each
write to disk would interfere with the workload. Buffered data can
be lost in a hang. The controller owns persistence of its results.

## Alternatives considered
- **Flush every output write to disk.** Loses less on a hang, but slows the process
  under test.
- **Ship output off the machine in real time as the guarantee.** Needs a remote
  system that is always connected, which conflicts with ADR 0001.

## Consequences
- Capture adds little overhead.
- After a reboot, remote systems read the evidence through normal log and file
  access, so captured output must outlive an agent restart (see Q14).
