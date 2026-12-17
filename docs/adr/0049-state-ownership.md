# 0049. One serving agent owns a state location

- **Status:** accepted
- **Date:** 2026-12-16

## Context
Each agent indexes retained request IDs at startup. Two agents sharing
state can each accept the same request and run it twice, breaking
[ADR 0027](0027-start-requests.md). Even a failed bind can come after
a competing agent has removed records under its own age limit (OPS-6).

## Decision
After configuration and credential validation, the serving agent creates
the agent directory if needed and takes a nonblocking exclusive OS lock
on `agent/agent.lock`. It does this before opening the log, reading or
changing process records, binding or publishing its address. If the lock
is busy or cannot be taken, startup fails with exit code 1 and an
explanation on stderr.

The lock lasts until process exit, including shutdown, because background
work can still touch state after the listener closes. Leave the file in
place. Unlinking it could let another agent lock a different file at the
same path. Runners neither take nor inherit this lock. They keep their
own locks ([ADR 0029](0029-runner-lock-and-control-files.md)) so a new
agent can take over while commands continue (REL-4).

## Alternatives considered
- Binding first would still allow two agents on different ports.
- A marker file alone survives a crash and blocks recovery.
- Continuing after a lock error leaves retries unsafe.

## Consequences
State requires a local file system with working locks. Stop older agents
that do not participate in locking before starting this version. A future
update must coordinate ownership with its fallback (Q66).
