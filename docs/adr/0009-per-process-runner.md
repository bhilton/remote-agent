# 0009. A small runner owns each tracked process

- **Status:** accepted
- **Date:** 2026-12-06

## Context
Tracked processes keep running when only the agent restarts (ADR 0003, REL-4).
A restarted agent is not their parent, so the operating system does not
reliably give it their exit status, and a process can finish or pass its
deadline while the agent is down. PROC-2 still requires a known outcome.

## Decision
Each tracked process is started by its own runner: the agent binary running in
a second mode. The runner:
- starts the command with stdout and stderr opened on files (ADR 0005),
- waits for it and writes the outcome to the process record on disk,
- enforces the deadline, and
- carries out interrupts: a graceful stop request first, then a forced kill of
  the whole process tree after the grace period.

The agent reads process state from the records on disk and asks runners to
act. It does not hold process state only in memory.

## Alternatives considered
- **No runner.** Processes picked up after an agent restart would end as
  "exited, status unknown", and deadlines would not be enforced while the
  agent is down.
- **One supervisor daemon for all processes.** A single point of failure with
  more code (ADR 0003).

## Consequences
- One extra small process per tracked process.
- The runner must stay minimal. Features belong in the agent.
- The process record format and the agent-to-runner control channel are a
  contract between versions, because a runner started by an old agent may be
  served by a newer one after an update.
- A self-update no longer has to wait for running processes, provided the old
  binary stays on disk while its runners live (Q18).
- If the runner itself is killed, the agent reports the process as
  interrupted.
