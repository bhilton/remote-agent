# 0003. Single agent process; interrupted work is reported, not resumed

- **Status:** accepted
- **Date:** 2026-12-06

## Context
Some workloads reboot the SUT on purpose. The agent can also be stopped and
started again while the system stays up, for example when the operating system
stops it around hibernation, or when it crashes or is updated. We need to
define what happens to tracked processes in each case.

## Decision
- The agent is a single long-running process. There is no supervisor daemon.
- After a **system reboot**, preserve every recorded final outcome,
  including an exit the runner recorded during shutdown. If the runner
  is gone and no final outcome is recorded, report `interrupted`
  ([ADR 0029](0029-runner-lock-and-control-files.md)). The agent never
  resumes or re-runs work.
- After an **agent-only restart**, tracked processes must still be running,
  and the restarted agent must pick them up again (REL-4). The agent does
  not kill its child processes when it exits unexpectedly.
- Starting the agent again is the job of the host's startup mechanism (a
  service, a cron `@reboot` entry or similar).
- A self-update may be deferred while processes are running.

## Alternatives considered
- **Classify every command running at shutdown as interrupted.** The
  [orderly reboot measurement](../experiments/2026-12-ubuntu-graceful.md)
  shows that a runner can record an exit during shutdown. Neither the exit
  code nor a later change of boot identity establishes why the command
  ended. Replacing its result could contradict a result already returned
  to a controller.
- **A supervisor daemon that owns all child processes.** Adds a second
  long-running component that must itself never crash.
- **Tie child processes to the agent's lifetime.** Deterministic, but a brief
  agent restart would kill a multi-day test.
- **Resuming multi-step work after a reboot.** That is orchestration and
  belongs to the remote system.

## Consequences
- A command can handle shutdown and exit successfully. The controller
  must check any workload-specific evidence it needs to establish that
  the work completed.
- Process records must be on disk by the time the process starts, so the agent
  can reconcile them at startup.
- Child processes must be started detached from the agent's lifetime.
- At startup the agent must tell a reboot from an agent-only restart, and must
  identify a process by more than its process ID, because IDs are reused.
- A restarted agent is no longer the parent of the processes it picks up, so
  a per-process runner records their exit status
  ([ADR 0009](0009-per-process-runner.md)).
