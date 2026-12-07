# Build plan

> **Draft for review.** Each milestone ends with its acceptance cases passing
> on Linux and Windows through the single-host flow
> ([ADR 0015](adr/0015-acceptance-testing.md)). The OpenAPI document grows
> with each milestone and is never written after the fact.

## M0. Skeleton and test harness
- Go module, repository layout, builds for all targets.
- Configuration loading and the three storage locations.
- Structured logging (OPS-3).
- Agent serves `GET /v1/agent` in developer mode on the loopback address.
- One command builds the agent, starts it and runs the acceptance suite.

## M1. Run and track a process
- Runner role, request and runner records on disk.
- Start, list, get and wait. Repeat-safe start with `request_id`.
- Commands as an argument list or as a script file (PROC-10).
- Completion reaches a waiting client within one second (PROC-9).
- Output captured straight to files. Read output by offset, and follow it.
- **Spike first:** detaching the runner from the agent on Windows.

## M2. Stop, deadlines and restarts
- Stop with grace period and forced kill of the whole tree.
- Leftover child processes stopped when the command exits (PROC-11).
- Deadlines enforced by the runner.
- Agent killed and restarted while a process runs: process is picked up.
- Reboot handling with a simulated boot identity.
- Cleanup on request and by age limit.
- **Spike first:** graceful stop on Windows (ADR 0014).

## M3. Files and log following
- File read with resume, write, stat, list, checksum, recursive delete.
- Directory as one archive.
- Following several files: globs, late-appearing files, rotation, cursor.

## M4. Security and startup notification
- Mutual TLS with two CAs, certificate reload, developer mode guard.
- Startup command and startup notification with retry.

## M5. Self-update
- Version upload and storage, self-check role.
- Handover from old agent to new, automatic fallback.
- Fixed entry path that starts the current version.
- **Spike first:** handing over the listening port on Windows.

## M6. Sessions and real machines
- Windows launcher service: desktop session, safe mode.
- Linux session start, documented.
- Stage 2 acceptance on virtual machines: real reboot, hang, hibernation.

## M7. Release readiness
- OpenAPI document complete and published.
- Command-line client. Python SDK, if adopted (Q35).
- macOS support checked against the suite.
- Installation and operations documentation. License.
