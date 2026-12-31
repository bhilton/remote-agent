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
  the tracked tree after the grace period ([ADR 0051](0051-linux-command-containment.md)).

The agent reads process state from the records on disk and asks runners to
act. It does not hold process state only in memory.

### Runner release (Q67.4)

Before publishing a process directory, the agent writes its nonempty
build version as `runner_version` in `request.json`. An empty build version
prevents publication and launch. The field identifies the
release selected to run the command. It is internal metadata, independent
of the record format and excluded from the request fingerprint. A retry
across an upgrade or rollback still refers to the original command.

The runner honors an existing verdict and an early stop as usual. Before
starting a command it requires a nonempty selected version exactly equal
to its own build version. Otherwise it records `start_failed` without
executing the command. Use a diagnostic that does not include either
version. Ordinary journal failure rules still apply (ADR 0029).

An agent reading a process never compares the selection to its own
release. Missing, empty, null or non-string attribution means unknown.
It does not invalidate an otherwise readable process, free its request ID
or disable unrelated starts. A selected version alone cannot establish
that a runner started, verified the selection or remains alive. Use the
runner lock for liveness (ADR 0029).

## Alternatives considered
- **Record the release in the command start event.** That event follows
  execution and a full disk can leave the journal empty. A separate
  initialization event adds another write and flush and still leaves a
  gap after launch. The published request already precedes launch.
- **Trust the executable path alone.** A misplaced binary could execute
  under the wrong release. The runner already reads the selected version
  before executing, so it can verify the selection without another write.
- **No runner.** Processes picked up after an agent restart would end as
  "exited, status unknown", and deadlines would not be enforced while the
  agent is down.
- **One supervisor daemon for all processes.** A single point of failure with
  more code (ADR 0003).

## Consequences
- One extra small process per tracked process.
- The runner must stay minimal. Features belong in the agent.
- Process records, including stored stop requests, are a contract between
  releases. A new agent must recover earlier outcomes and the fallback
  must be able to read records written before rollback (ADR 0021).
- Runner independence protects work during an agent restart (REL-4).
  A planned release switch requires all runners to exit (ADR 0013).
- If the runner dies without recording a final outcome, the agent
  reports `interrupted`. A recorded outcome stands (ADR 0029).
