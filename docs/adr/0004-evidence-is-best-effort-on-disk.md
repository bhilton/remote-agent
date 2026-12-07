# 0004. Evidence is best-effort capture on local disk

- **Status:** accepted
- **Date:** 2026-12-06

## Context
REL-1 asks the agent to preserve as much evidence as possible when the SUT
hangs or reboots. Stronger guarantees cost performance (PERF-1).

## Decision
Evidence means process records and captured output written to local disk while
the process runs. Writes are not forced to disk one by one. Data still in
operating system buffers at the moment of a hard hang may be lost, and that is
acceptable.

## Alternatives considered
- **Flush every write to disk.** Loses less on a hang, but slows the process
  under test.
- **Ship output off the machine in real time as the guarantee.** Needs a remote
  system that is always connected, which conflicts with ADR 0001.

## Consequences
- Capture adds little overhead.
- After a reboot, remote systems read the evidence through normal log and file
  access, so captured output must outlive an agent restart (see Q14).
