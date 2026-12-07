# Build plan

> **Draft for review.** Each milestone ends with its acceptance cases passing
> on Linux and Windows through the single-host flow
> ([ADR 0015](adr/0015-acceptance-testing.md)). The OpenAPI document grows
> with each milestone and is never written after the fact.

Built: M0, M1, M2 and M3. The decision records that M3 wrote are proposed
until they are accepted: ADR 0032 and ADR 0033.

## M0. Skeleton and test harness
- Go module and repository layout
  ([ADR 0021](adr/0021-repository-layout-and-client.md)). Builds for all
  targets.
- Configuration loading and the storage locations
  ([ADR 0019](adr/0019-configuration.md)).
- Structured logging to files (OPS-3, [ADR 0020](adr/0020-agent-log.md)).
- `remote-agent serve --dev` serves `GET /v1/agent` on the loopback address:
  version, operating system, architecture, start time and developer mode.
- Without `--dev` the agent refuses to start (SEC-8).
- `client` package and `api/openapi.yaml`, each with the first endpoint.
- `go test ./acceptance/...` builds the agent, starts it and runs the suite
  ([ADR 0022](adr/0022-acceptance-harness.md)).
- Hosted CI on Linux (x86-64 and ARM64) and Windows for every change and on
  macOS for pushes to `main`, with a cross-build of every target.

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
- Boot identity and boot mode, reported by `GET /v1/agent`
  ([ADR 0023](adr/0023-boot-identity-and-boot-mode.md)).
- Reboot handling with a simulated boot identity.
- Cleanup on request and by age limit.
- **Spike first:** graceful stop on Windows (ADR 0014).
- **Spike first:** the boot identity source on Windows (Q45).

## M3. Files and log following
- File read with resume, write, stat, list, checksum, recursive delete.
- Directory as one archive.
- Following several files: globs, late-appearing files, rotation, cursor.
- **Spike first:** renaming and removing a file on Windows while the agent
  holds it open ([ADR 0033](adr/0033-following-files.md)).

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
- macOS: review of any acceptance cases that fail or are skipped there.
- Installation and operations documentation. License.
