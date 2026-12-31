# 0010. Separate locations for binaries, configuration and state

- **Status:** accepted
- **Date:** 2026-12-06

## Context
The agent typically runs from a persistent volume that survives a reimage of
the operating system. The same volume is used when the SUT boots its installed
operating system and when it boots a Linux recovery environment. Binaries are
replaced by updates, while configuration and credentials must carry over.

## Decision
The agent uses three separately configurable locations:
1. **Binaries.** Replaced by updates.
2. **Configuration and credentials.** Carried over across updates.
3. **State.** Process records, captured output and the agent's own logs.

Binaries normally live on the persistent volume. State normally lives on the
operating system volume, because the persistent volume is slower to write.
State is then lost at a reimage, which is the usual expectation. Either can be
placed elsewhere by configuration. When history must survive reimaging,
use [independent persistent state directories](0053-serving-instance-identity.md)
for normal and recovery. Each agent interprets only its own history.

## Alternatives considered
- **One directory for everything.** Simpler, but an update that replaces the
  directory would also replace configuration and credentials.
- **Operating system conventions** (registry, `/etc`, per-user profile
  folders). These are lost when the OS is reimaged.

## Consequences
- The volume can hold builds for more than one operating system side by side.
- Capture performance depends on the chosen state volume (PERF-1).
- The persistent volume must be writable by both operating systems when
  they share it. Do not assume POSIX permissions or symbolic links.
- Each state directory requires a local file system with working locks.
  The [agent lock](0049-state-ownership.md) protects one history and
  [runner locks](0029-runner-lock-and-control-files.md) protect individual
  processes across agent restarts.
- A persistent volume can appear under different mount paths. Keep
  record formats independent of the OS and locate captured files
  relative to state. Each request records its boot identity so the
  original agent can distinguish reboot from runner loss (ADR 0023).
  The [recovery agent](../recovery.md) can read normal logs and output
  as files. Consult the original agent for process outcomes.
- A deployment may instead copy the agent onto the operating system volume.
  Both arrangements must work.
