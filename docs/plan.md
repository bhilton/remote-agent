# Build plan

Each milestone ends with its acceptance cases passing on Linux and Windows
through the single-host flow
([ADR 0015](adr/0015-acceptance-testing.md)). The OpenAPI document grows
with each milestone and is never written after the fact.

Built: M0, M1, M2, M3, M5 and M6. Of M4, the list of processes in pages
([ADR 0039](adr/0039-process-list-in-pages.md)) and the `disk_full` error
([ADR 0012](adr/0012-http-api.md)) are built. Q61 is settled. Tracked commands
have no capture limit or truncation flag
([ADR 0005](adr/0005-processes-write-output-directly-to-files.md)).
Start and lookup can wait and return captured output (PROC-12,
[ADR 0043](adr/0043-wait-and-output-on-start.md)). The PERF-1
[measurement experiment](experiments/2026-12-perf.md) has hosted baselines.
Representative runs including TLS and target selection remain open
([ADR 0044](adr/0044-performance-measurements.md)).
In M5 the agent and Go client support mutual TLS with separate CAs.
Focused acceptance cases cover authentication, HTTP/1.1, credential
replacement and developer mode. Representative acceptance cases run in
both modes ([ADR 0022](adr/0022-acceptance-harness.md)).
The PERF-1 experiment compares
transfers in both modes and measures fresh TLS requests, handshakes
and agent credential loading. All three hosted runs passed.
M6.1 runs an argument-list command from the standalone Python controller
over mutual TLS, waits and collects captured output (ADR 0045). The agent
and Go client support per-request heartbeats for output and logs as a
prerequisite for M6.2 ([ADR 0046](adr/0046-live-stream-heartbeats.md)).
M6.2 follows live captured output and application logs from Python,
resumes interrupted reads and reports collection gaps
([ADR 0045](adr/0045-first-controller.md)). M6.3 transfers individual files
from Python with verified uploads and resumable downloads. M6.4 recovers
command submission, monitoring and captured output across agent restarts
and exercises live following and transfers against a restarted HTTPS
agent (REL-4, ADR 0045). M6.5 evaluated the HTTP contract (Q79 to Q86)
and settled the scope of the supported Python client (Q35, ADR 0021).
M6.6 omits captured output on default-mode waits and recovery probes.
It records the outcome before collecting both streams (Q86, ADR 0045).
M7.1 settles the Stage 2 acceptance architecture (Q68,
[ADR 0022](adr/0022-acceptance-harness.md)). M7.2 builds and exercises the
[portable acceptance bundle](../acceptance/bundle/README.md).
M7.3 configures infrastructure waits in both stages, including nested
requests and helper synchronization (ADR 0022). M7.4 exercises the host-side
[reboot controller](adr/0047-disruptive-reboot-controller.md) against a
scripted HTTPS target with independent simulated event and assignment
observations. It checks bounded recovery, retained evidence, interruption
and boot identity. M7.5 delivered the portable bundle from macOS and ran
the [ordinary suite on Ubuntu 24.04 ARM64](experiments/2026-12-ubuntu-arm64-bundle.md)
without Go or a checkout. Full-disk and two group ownership cases skipped.
M7.6 [confirmed a forced restart on the same Ubuntu ARM64 guest](experiments/2026-12-ubuntu-reboot.md)
using SSH and a controlled workload. M7.7 [rehearsed preparation](experiments/2026-12-ubuntu-rehearsal.md)
with the external controller and real Ubuntu ARM64 agent, verified HTTPS
assignment and workload liveness, and checked normal completion.
M7.8 [verified REL-2 across one forced Ubuntu ARM64 restart](experiments/2026-12-ubuntu-rel2.md).
The host confirmed guest continuity and a new kernel session, started
one recovery agent and verified the original process outcome, reason
and changed boot identity.
M7.9 [measured one orderly Ubuntu ARM64 reboot](experiments/2026-12-ubuntu-graceful.md).
The initial measurement failed its interruption check with `exited`
and code 143 (Q72). Q88 preserves recorded final outcomes across reboot.
The [orderly reboot rerun](experiments/2026-12-ubuntu-graceful.md#q88-rerun)
passed with code 143. Simulated recovery verifies that exits 0, 5 and
143 survive while unfinished work without a runner is interrupted.
M7.10 [verified host evidence through a forced Ubuntu ARM64 guest stop](experiments/2026-12-ubuntu-nonreturn.md).
The controller passed after the full observation window with the
process unverified and REL-2 inconclusive. Restoration ran separately.
M7.11 ships the headless Linux systemd unit (ADR 0048) and
[verified REL-4 on Ubuntu ARM64](experiments/2026-12-ubuntu-systemd.md)
across restart, stop/start and automatic recovery after an agent kill.
M7.12 enforces one agent per state location and checks recovery with a
live runner ([ADR 0049](adr/0049-state-ownership.md), part of Q66).
M7.13 protects retained request IDs across agent restarts when the
request is readable but other process records are not (PROC-2, ADR 0027).
Unreadable request records and version compatibility remain open under Q67.
M7.14 bounds encoded process pages and individual process responses,
including diagnostic text (PROC-2, Q81, ADR 0039).
M7.15 verified [unattended startup and recovery](experiments/2026-12-ubuntu-service-boot.md)
of the enabled shipped service across an orderly Ubuntu ARM64 reboot
(REL-3, OPS-1, REL-2, PROC-2, ADR 0048).
M7.16 verified [full-volume recovery and upload failure](experiments/2026-12-ubuntu-full-state.md)
on Ubuntu ARM64. Requests report `disk_full` when the agent cannot
create a runner lock or save a verdict (PROC-2, Q61, ADRs 0012 and 0029).
Two group ownership cases on ARM64, desktop sessions, hard hangs, other
disruptions and Ubuntu x86-64 and Windows 10 guest runs remain open.

The milestones after M3 are ordered so that each one is tested by the next
before more is built on it: the API by a real controller, and what M1 to M3
assume about processes, files and restarts by real machines. Self-update
comes after both, because how the agent is started and restarted on a real
machine decides how a handover has to work.

The contracts of M4 come before mutual TLS because nothing in them depends
on it, and no client holds them yet. Mutual TLS comes before the first
controller, which is what tries certificates from a client's side, and
before an agent is put on a network.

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
- Hosted CI on Linux (x86-64 and ARM64) and Windows for every change, with
  a cross-build of every target.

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

## M4. Contracts that are cheap to change now
Each of these is part of what a client depends on, and none has a client
yet.
- `GET /v1/processes` with a limit and a way to continue (Q64).
- An error code for a full disk and the limits of what a process record
  can say about captured output (Q61).
- A start request that waits for the end and returns the captured output,
  so that a short command takes one request (PROC-12, Q75). It is here so
  that the first controller is written against it.
- Targets for PERF-1, from measurements on Linux and Windows. One of the
  measurements is a trivial command from the request to its known outcome
  (Q75).

## M5. Mutual TLS
Without it the agent cannot be put on a network (SEC-8).
- Mutual TLS with two CAs, certificate reload, developer mode guard
  ([ADR 0008](adr/0008-mutual-tls.md)).
- **Decide first:** what replacing a certificate does to connections that
  are open (Q57), and whether the agent offers HTTP/2 (Q70). Decided: a
  replaced file applies to connections opened from then on, open
  connections stay, and a client is cut off by replacing the client CA and
  restarting the agent
  ([ADR 0041](adr/0041-replaced-certificates-apply-to-new-connections.md)),
  and the agent speaks HTTP/1.1 only ([ADR 0037](adr/0037-http-1-1-only.md)).
  Each peer checks validity against its own clock (Q73). A credential
  load failure ends that handshake (Q74).
- Run representative exchanges under mutual TLS and in developer mode,
  including interrupted uploads, streaming and recovery after an agent
  restart. Simulated reboots require developer mode
  ([ADR 0022](adr/0022-acceptance-harness.md)).
- Repeat the PERF-1 transfer measurements under TLS and measure the
  cost of loading credentials and completing a handshake (ADR 0041).

## M6. A first controller
- A small real client of `/v1`, in the language of the first controller
  ([ADR 0012](adr/0012-http-api.md)). It starts a command, waits for it,
  follows its output and its logs, moves files, and gets past a restart of
  the agent, against agents on Linux and Windows.
- What it finds missing or wrong in the API becomes an open question in
  `design.md` before anything else is built on that part.
- M6.5 evaluates the HTTP API and decides the scope of Python support (Q35).
- **M6.6 (Q86).** In the Python controller's default mode, keep inline
  output on submission for short commands. Omit it on later waits and
  recovery lookups so long commands do not repeatedly send discarded
  prefixes. Collect output after completion, preserving the known outcome,
  partial evidence and independent stream recovery. Exercise repeated
  unfinished waits and failures during final collection using the existing
  API (PROC-4, PROC-12, LOG-1, REL-4, ADR 0045).

## M7. Real machines and the launcher
- Stage 2 acceptance on Windows 10 and Ubuntu 24.04 virtual machines
  (Q68, [ADR 0022](adr/0022-acceptance-harness.md)). Build the portable
  bundle and verify ordinary cases without Go or a checkout in the guest.
  For disruptive cases, verify that an external controller retains evidence
  even when the guest never returns. Check a confirmed violation, a known
  setup failure and inconclusive runs where the event or continuity of
  the assigned target cannot be established. Verify that a slow guest can
  have longer observation waits without changing command deadlines and
  that retries end within the recovery budget. Choose delivery and event
  controls when the test environment is known.
- Real reboot, hang, hibernation, fast startup, logoff and a stop by the
  operating system (Q47, Q52, Q54).
- How the agent is started on each system, and as which account: a systemd
  unit on Linux, from a unit file that the project ships with
  `KillMode=process` and that an acceptance case runs the agent under
  ([ADR 0040](adr/0040-unit-file-keeps-runners-alive.md), Q62, Q72; what a
  unit does to runners is measured in
  [experiments/2026-12-systemd-unit.md](experiments/2026-12-systemd-unit.md)),
  and
  the Windows launcher service for the desktop session and safe mode
  ([ADR 0006](adr/0006-windows-session-launcher-is-optional-component.md)).
- Linux session start, documented (PROC-8).
- The process tree on Linux (Q51) and the script interpreter in a recovery
  environment (Q44).
- **Before an agent is put on a machine whose state has to outlive that
  version:** the formats of the records, of a stored start request and of
  the follow cursor are frozen, the version of the binary goes into a
  runner's records, and a state directory and a cursor written by that
  version are kept as test fixtures (Q67,
  [ADR 0021](adr/0021-repository-layout-and-client.md)). Until this step
  the formats may change freely.

## M8. Self-update
- **Prototype first:** the handover under a systemd unit and under the
  launcher, and how to transfer exclusive state ownership during fallback
  (Q34, Q66). Under a systemd unit a stand-in has been measured
  ([experiments/2026-12-systemd-unit.md](experiments/2026-12-systemd-unit.md)):
  the handover as designed does not complete there, and Q66 lists what
  does.
- Version upload and storage, self-check role.
- Handover from old agent to new, automatic fallback.
- Fixed entry path that starts the current version.
- **Spike first:** handing over the listening port on Windows.

## M9. Startup notification
Until it exists a controller learns of a restart by asking the agent.
- Startup command and startup notification with retry (CONN-3, CONN-5).
- **Decide first:** which CA verifies the remote service (Q43).
- A record of the previous agent start, and of the processes not yet
  reported as interrupted.

## M10. Release readiness
- OpenAPI document complete and published.
- Command-line client.
- Design the Python package interface and compatibility policy (Q87)
  before building the supported client (Q35, ADR 0021). Exercise the
  package through the example and cover operations outside its workflows.
- macOS: what is weaker there, documented (PLAT-2).
- Installation and operations documentation. License (Q20).
