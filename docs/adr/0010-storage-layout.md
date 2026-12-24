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
- If state is placed on the persistent volume instead, an agent running under
  one operating system can see records written under another. Record formats
  must therefore not depend on the OS, and each record must say which boot it
  belongs to. An agent never tries to pick up a process from a different boot.
- The persistent volume normally uses a file system that both Windows and
  Linux can write (for example NTFS). The agent must not rely on POSIX file
  permissions, symbolic links or locking behavior there.
- Paths inside records are stored relative to the state location, because the
  volume may be mounted at a different path in each environment.
- A deployment may instead copy the agent onto the operating system volume.
  Both arrangements must work.
