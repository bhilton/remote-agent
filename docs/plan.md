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
Q67.1 [reproduced duplicate execution](experiments/2026-12-request-recovery.md)
after request damage and settled the admission policy in
[ADR 0027](adr/0027-start-requests.md). Q67.2 publishes the prepared
directory by rename and records identity explicitly in format 2. An
unreadable execution field or fingerprint no longer frees a readable
request ID. Q67.3 (PROC-2, REL-2, REL-4) blocks new commands after incomplete recovery and
protects unresolved records until repair and restart. Q67.4 records the
selected runner release before publication and checks it before command
execution (PROC-2, REL-4, OPS-2, [ADR 0009](adr/0009-per-process-runner.md)).
Q67.5a checks process records and request fingerprints against a
[development baseline](../acceptance/testdata/processes/README.md).
Q67.5b checks [version 1 follow cursors](../internal/follow/testdata/compatibility/README.md)
and resume on the same files across idle switches between two builds
of the same source (LOG-2 to LOG-4, OPS-2, ADR 0033).
Q67.5c defines the [deployment gate](state-compatibility.md)
and checks each generation of cursor fixtures. The formats remain
provisional. Testing actual release pairs remains in M8.
M7.14 bounds encoded process pages and individual process responses,
including diagnostic text (PROC-2, Q81, ADR 0039).
M7.15 verified [unattended startup and recovery](experiments/2026-12-ubuntu-service-boot.md)
of the enabled shipped service across an orderly Ubuntu ARM64 reboot
(REL-3, OPS-1, REL-2, PROC-2, ADR 0048).
M7.16 verified [full-volume recovery and upload failure](experiments/2026-12-ubuntu-full-state.md)
on Ubuntu ARM64. Requests report `disk_full` when the agent cannot
create a runner lock or save a verdict (PROC-2, Q61, ADRs 0012 and 0029).
M7.17 adds optional parent creation to file uploads in one PUT
(`create_parents=true`, Q91, FILE-1, FILE-2, ADR 0032). The Go client
exposes `WriteFileOptions.CreateParents`. By default parents must exist.
M7.18 adds exclusive directory creation through `MakeDirectoryWithOptions`
(Q89, Q90, FILE-5, ADR 0032). An occupied final name returns 409
`already_exists`.
M7.19 [tested directory traversal](experiments/2026-12-directory-traversal.md)
(Q90, FILE-5, PLAT-1, PLAT-2). Linux refused a same-device bind mount
and a tmpfs in the Ubuntu ARM64 guest. On Windows Server 2022 and 2025,
raw substitute names distinguished ordinary and dangling junctions
and a junction to a mounted folder from the mounted volume itself.
Both runners removed all three known child junctions while preserving
the external data and mount association. Identification without known
targets and Windows 10 validation remain open. Hold M7.20 until these
checks establish safe handling of junctions and mounted folders.
M7.21 establishes a cursor at each log's observed end with
`once=true&start=end` (Q94, LOG-2 to LOG-4, ADR 0033). The Go client
exposes `FollowOptions.StartAtEnd`. Resume uses the ordinary cursor.
M7.22 selects tar members with repeated `include` and `exclude` patterns
(Q95, FILE-3, FILE-4, ADR 0032). The Go client exposes
`ArchiveDirectoryWithOptions`. Omitting selectors keeps the whole tree.
M7.23 reports available OS release, account, elevation and directory
observations at startup through `GET /v1/agent` (Q96, OPS-8, PRIV-1,
ADR 0050). Service account and recovery environment checks remain open.
M7.24 queries filesystem capacity and available bytes for an existing
directory through `GET /v1/files/space` and the Go client method
`FilesystemSpace` (Q96, OPS-8, ADR 0050).
M7.25 [verified the workflow on Ubuntu ARM64](experiments/2026-12-framework-workflow.md)
in `TestFrameworkWorkflow` with exclusive
workspace creation in both transports. Its in-place cleanup variant
remains pending with M7.20.
Q51 [reproduced surviving children on Ubuntu ARM64](experiments/2026-12-linux-process-tree.md)
after stop, deadline and ordinary exit (PROC-5, PROC-6, PROC-11).
Q51.1 [tested a private cgroup per command](experiments/2026-12-linux-command-cgroups.md)
under delegated services as root and an ordinary user, including restart
(REL-4, PRIV-1). Q51.2 settled [Linux containment policy](adr/0051-linux-command-containment.md)
and the admission contract. Q51.3a implements private cgroup placement,
graceful signaling, forced termination and empty subtree removal in the
Linux runner. Q51.3b integrates selection, the startup check, admission,
service delegation and controller reporting. Q51.4a
[measured recovery after runner loss](experiments/2026-12-linux-cgroup-recovery.md)
and settled [recovery policy](adr/0052-linux-cgroup-recovery.md).
Q51.4b [measured durable ownership](experiments/2026-12-linux-cgroup-ownership.md)
and adds intentional release, deletion and expiry
protection and empty-group collection. Q51.4c recovers verified
abandoned groups, including inherited runner loss, and resumes cleanup
after agent restart. Q51.4d.1 reports cleanup separately from each
outcome and preserves the disposition through owner reclamation.
[Completion measurements](experiments/2026-12-linux-cgroup-cleanup.md)
cover response time, throughput and marker publication.
Q51.4d.2 checks outstanding cleanup before new work and reports dynamic
readiness to controllers. [Admission measurements](experiments/2026-12-linux-cgroup-admission.md)
cover active commands, released helpers and retained history.
Q51.5a requires delegated tests in both Ubuntu jobs as root and an
ordinary user. [Hosted timings](experiments/2026-12-linux-delegated-ci.md)
cover the additional step. Q51.5b.1 checks the delegated runner with
three descendant arrangements together. Q51.5b.2a exercises them through
the controller, including concurrent commands, replay and recovery.
Q51.5b.2b verifies standalone refusal and continued management without
delegation. Q51.5b.3a checks service replacement with a running command
under root and an ordinary account. Q51.5b.3b verifies command trees,
request replay, concurrent work, independent stops and confirmed cleanup
across all three service events under both accounts.
Q79.1 [measured retries](experiments/2026-12-target-continuity.md)
across changes of agent credentials, state directory and boot mode.
Q99.1 exposes the [serving instance](adr/0053-serving-instance-identity.md)
through agent inspection in Go and Python. Q99.2a checks the instance
at command admission and preserves it through retries. Q99.2b covers
replay and first execution across replacement, configured recovery and
credential renewal. [Hosted timings](experiments/2026-12-command-transition-ci.md)
cover the added test cost. Q99.3 distinguishes a refused submission
from an uncertain outcome in Python and exercises disconnects with
retained and independent state. [Controller test timings](experiments/2026-12-controller-recovery-ci.md)
cover the new cases. Q99.4a exercises [independent recovery state](recovery.md)
with damaged request indexes and evidence collection over mutual TLS.
[Hosted timings](experiments/2026-12-independent-recovery-ci.md) cover
the case. The [Q99.4b.1 storage experiment](experiments/2026-12-recovery-roots.md)
verified separate Ubuntu 24.04 and 26.04 boots with a shared cache on VZ.
Q99.4b.2a adds an opt-in [service qualification](recovery-qualification.md)
for automatic startup, evidence collection and repair across both guests.
The [qualification results](experiments/2026-12-rescue-service.md)
cover three consecutive runs and the hosted cost of the scripted tests.
The [Q99.4b.2b.1 experiment](experiments/2026-12-storage-failures.md)
measures startup with missing, incorrect and read-only storage.
The [Ubuntu storage profile](operations.md#ubuntu-with-persistent-state)
checks the mounted volume before execution on normal and rescue boots
(Q99.4b.2b.2a). The [measurements](experiments/2026-12-storage-guard.md)
cover the four faults, restoration, healthy recovery and hosted test cost.
The [storage fault case](recovery-qualification.md#storage-faults)
checks missing declarations, substitute volumes and read-only mounts
on both guests (Q99.4b.2b.2b.1). See the [two runs and CI costs](experiments/2026-12-storage-guard.md#automated-storage-faults-q994b2b2b1).
Python integration checks inspection
across service unavailability and return at the same address.
Automation of the detached cache case is deferred (Q99.4b.2b.2b.2).
Reimaging and physical deployment qualification remain open
(Q99.4b.3 and Q99.4b.4).
Two group ownership cases on ARM64, desktop sessions, hard hangs, other
disruptions and Ubuntu x86-64 and Windows 10 guest runs remain open.

Q87.1 settled the [supported Python client](#supported-python-client)
design. Q87.2a delivers [inspection and explicit version checks](../python/README.md)
through an installed wheel. Q87.2b shares inspection and HTTPS setup
with the example and exercises both consumers against the same wheel.
Q87.3a submits immutable commands, looks up processes and waits for
outcomes with optional inline output. Q87.3b.1 lists, stops and removes
processes. Q87.3b.2 reads finite stdout and stderr snapshots by offset.
Q87.3c.1 classifies transient communication failures. Q87.3c.2 isolates
invalid captured output by stream. Q87.3c.3 runs both example command
modes through the installed client and exercises recovery across agent
restarts. Q87.4a inspects target paths, available space and SHA-256
checksums. Q87.4b creates directories, lists entries and removes paths.
Q87.4c streams finite file reads and resumes from retained byte offsets.
Q87.4d verifies file uploads against the size and SHA-256 in the reply.
Q87.4e streams selected directory contents as a tar archive. Q87.4f
uses the installed wheel for standalone transfers and a combined
file and command workflow. Q87.5.1 follows captured
output with heartbeats and explicit cancellation. Q87.5.2.1 records baselines
and collects complete application log batches. Q87.5.2.2 follows logs
continuously with explicit recovery and cancellation. Q87.5.3 uses the
installed wheel for live collection in the example. Q87.5a.1 runs the
standalone workload locally and evaluates its evidence. Q87.5a.2a deploys
and supervises it remotely and collects final evidence. Q87.5a.2b.1
follows workload evidence through the handoff to final collection.
Q87.5a.2b.2 delivers ordered callbacks. Q87.5a.2c simulates a planned
disconnect with a real acknowledgment write. Q87.6a checks the installed
client's operation coverage, concurrency and worker isolation. Q87.6b
verifies live recovery across a dropped connection and agent replacement.
Q87.6c verifies independent deadlines, abnormal exit and incomplete
evidence through the installed wheel.
M10.1 assembles and validates a local [release candidate](release.md).
M10.2a qualifies those exact files on a native host. M10.2b shares one
assembly across the hosted matrix. M10.3a queues main builds and combines
required CI results in `check`. M10.3b publishes the same files on main.
The [developer commands](#developer-commands) cover local checks and
shared Linux CI steps. M10.4a verified the [installation guide](installation.md)
on Ubuntu ARM64. [M10.4b](#m10-release-readiness) verified v0.1.3 and
v0.1.4 on all three hosted targets. DOC-1 routes readers to installation,
integration and development tasks from the [README](../README.md).
DOC-2a covers [deployment and initial readiness](operations.md).
DOC-2b covers [maintenance](operations.md#maintain-the-agent) and
[troubleshooting](operations.md#troubleshoot-the-agent).
DOC-3a covers the [first Python command and recovery](../python/README.md#run-a-command).
DOC-3b covers [file transfers, streaming and evidence](../python/README.md#choose-an-evidence-collection-method).
DOC-3c covers [workload integration](workload-events.md).
DOC-4a covers [command supervision and recovery](architecture.md).
DOC-4b covers [HTTP integration](api.md).
DOC-5a covers [development and testing](../README.md#development).
DOC-5b covers [dependency review](dependencies.md) and [releases](release.md).
DOC-5c covers [coding-agent guidance](../AGENTS.md) and the shared
[development workflow](development-workflow.md).
Next, review requirements and history in [DOC-6](#documentation-review).
The Windows 10 checks in the [combined workflow](#verify-the-combined-workflow)
remain open. M7.19 completed the traversal experiment. M7.20 remains
on hold pending target validation. The [review tracker](framework-api-review.md) records
the decisions and experiments. M4 representative measurements remain open.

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
- Check completion notification under load and qualify the normal
  one-second target separately (PROC-9, [ADR 0016](adr/0016-waiting-for-completion.md)).
- Output captured straight to files. Read output by offset, and follow it.
- **Spike first:** detaching the runner from the agent on Windows.

## M2. Stop, deadlines and restarts
- Stop with grace period and forced kill of the tracked tree (ADR 0014).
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
- Measure the distribution from `finished_at` to client receipt on
  representative targets, both idle and during file transfers and
  workload disk activity (PROC-9, PERF-1). Compare with the
  [hosted Windows investigation](experiments/2026-12-windows-process-wait.md).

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

### Framework API changes before Windows 10

Start with the common setup operations, then cover log observation,
collection and target inspection. Finish with one portable test of the
whole workflow. The sequence below is the progress record. Check off each
item with its merged change or experiment and update the Built summary.
Record outstanding target checks separately from implementation.

Each code slice follows the repository review process. Deliver the
[OpenAPI contract](../api/openapi.yaml), agent, public Go client and
black-box acceptance cases in the same commit. Preserve existing calls
and wire defaults. Omit unused options and return errors without silently
retrying weaker requests. Test request validation before side effects.
Keep strict response checks in the suite and tolerate added fields in
public clients. Run the normal local checks and hosted Linux and Windows
jobs for each change. Use both transports for distinct transport behavior
([ADR 0022](adr/0022-acceptance-harness.md)).

#### Prepare the workspace

- [x] **M7.17 — Upload with missing parents** (Q91, FILE-1, FILE-2,
  [ADR 0032](adr/0032-file-access.md)). Add `create_parents=true` to
  `PUT /v1/files/content`. Validate the path, boolean and mode before
  creating directories. Exercise one PUT to a nested path, empty files,
  simultaneous uploads sharing parents, an obstructed parent and failure
  mid-transfer. Existing siblings and the old destination must survive
  an interrupted body. Created parents may remain. Confirm omitted and
  false options retain the missing-parent error and mode affects only
  the file. Test explicit zero mode on the wire. Preserve the public Go
  client's existing zero-value behavior.
- [x] **M7.18 — Exclusive directory creation** (Q89, Q90, FILE-5,
  ADRs 0032 and 0034). Extend mkdir with `exclusive` while preserving
  requests without a body, `{}`, JSON validation and browser protection.
  Race two requests from one controller with missing parents. Expect
  one 201 and one 409 `already_exists`. Check files, directories and
  dangling links. Keep unsupported options rejected until implemented.
- [x] **M7.19 — Spike first for in-place cleanup** (Q90, FILE-5,
  PLAT-1, PLAT-2). Record in [experiments](experiments/) how each target
  detects roots, intermediate redirects, child links, junctions and mount
  crossings, including mounts on the same device. Use isolated disposable
  fixtures with an untouched sentinel outside the tree. Test root refusal
  without ever attempting destructive cleanup on a live filesystem root.
  Establish how to stop safely before descending when traversal is
  uncertain. A lexical root check and recursive removal alone are
  insufficient. Record unverified platform cases for Windows 10.
- [ ] **M7.20 — Empty in place** (Q89, Q90, FILE-5, ADR 0032). Depends
  on M7.18 and a safe traversal design from M7.19. Add `clean`. Reject
  both options true before mutation. Verify 201 for missing and 200 for
  existing directories. Remove hidden and nested content while keeping
  root identity, ownership, permissions and ACLs. Refuse unsafe paths,
  preserve external sentinels and report the first removal failure even
  after partial progress. Verify no automatic replay after a lost reply.

M7.20 is on hold. Compare junctions and mounted volumes on Windows 10
using the [target checks](experiments/2026-12-directory-traversal.md#windows-x86-64).
Keep unsupported traversal paths closed to cleanup. Do not substitute
delete and recreate. The controller excludes writers throughout preparation.
M7.21 through M7.24 can each be verified independently.

#### Observe and collect

- [x] **M7.21 — Establish an end cursor** (Q94, LOG-2 to LOG-4,
  [ADR 0033](adr/0033-following-files.md)). Complete before freezing
  cursor fixtures in M7. Accept `start=end` only with `once=true` and
  no supplied cursor. Reuse file identity and the trailing checksum.
  Verify bounded reads on a large historical log, no historical data
  frames, a final cursor even with no matches and visible read errors.
  Append between checkpoint and resume, restart the agent and verify
  delivery. Exercise rotation, truncation and late files. Keep ordinary
  follow and resume behavior unchanged.
- [x] **M7.22 — Select archive members** (Q95, FILE-3, FILE-4,
  ADR 0032). Match repeated `include` and `exclude` against relative
  slash-separated names with identical case-sensitive behavior across
  targets. Validate before streaming. Cover zero-depth and nested `**`,
  character classes, overlapping matches, empty directories, links,
  excluded unreadable subtrees and an empty tar for no matches. Check
  that selected read failures interrupt the stream. Clarify the stable
  source assumption and root versus child link behavior in the contract.
  Compare unfiltered output with the existing tree cases.

#### Inspect the target

- [x] **M7.23 — Report startup context** (Q96, OPS-8, PRIV-1,
  [ADR 0050](adr/0050-target-inspection.md)). Extend `GET /v1/agent`
  with `os_distribution`, `os_version`, `user`, `elevated`, `cwd`,
  `state_dir` and `temp_dir`. Keep platform lookups compatible with
  cgo-disabled builds. Compare a default tracked child's identity and
  directory with the response. Verify an explicit working directory
  override, false versus unknown elevation, unavailable OS data and a
  client decoding a response without the additions.
- [x] **M7.24 — Query filesystem space** (Q96, OPS-8, ADR 0050).
  Query an existing directory at request time through `GET /v1/files/space`.
  Check total and account-available bytes against the target OS. Cover
  missing, inaccessible and wrong-type paths. Distinguish zero available
  bytes from failure. Exercise separate workspace and state volumes,
  including exhausted state, using the disposable
  [full-volume fixture](experiments/2026-12-ubuntu-full-state.md).
  No tracked command should be needed to answer the query.

#### Verify the combined workflow

- [x] **M7.25 — Portable framework exercise** (FILE-1 to FILE-5,
  LOG-2 to LOG-4, PROC-2, OPS-8). Use the Go client and
  `acceptance/testprog` in developer mode and over mutual TLS. Inspect
  the target, prepare an assigned workspace, upload a nested fixture and
  establish a cursor on a retained log outside the cleaned tree. Run a
  tracked command which appends a fresh marker and produces artifacts.
  Reject a stale match, save the outcome, check exact filtered tar members
  and resume a separate large file by offset. Verify required evidence
  before cleanup. If M7.20 is blocked, exercise exclusive creation and
  leave the clean variant explicitly pending.

Build the [portable bundle](../acceptance/bundle/README.md) from a clean
commit. Record the revision, executed cases, results and skips. Carry the
same revision into the Windows 10 run. Check locked children, junctions,
ACL preservation, case-sensitive archive selection, rotation with open
handles, account and elevation under service and interactive launches,
and volume reporting. Resolve any deferred M7.19 safety question before
exercising clean on that platform. Hosted Windows results do not close
the Windows 10 checks.

**Scope boundaries.** Q92 leaves occasional tree uploads to the framework
and Q93 keeps message matching and readiness there. Q97 and Q98 inform
compatibility checks now. Update handover and direct rollback between
controller pins remain in M8 after the Q34, Q66 and Q67 work.

### Supported Python client

Move the [example controller](../examples/controller/README.md) to the
installed wheel as each operation becomes available. Keep its recovery
policies and exercise each migrated workflow against real agents.

- [x] **Q87.1 — Design.** [ADR 0054](adr/0054-python-client.md) defines
  the interface, compatibility guarantees and release artifacts (Q35).
- [x] **Q87.2a — Package and inspect.** Install the typed wheel in a clean
  environment. Check consumer type information and exercise mutual TLS,
  transport timeouts, structured errors, inspection and explicit version
  checks on Python 3.14 and 3.15 on Linux and Windows (SEC-5, OPS-8).
- [x] **Q87.2b — Migrate the example.** Use the installed client for
  inspection and share transport and credential handling. Preserve the
  CLI's instance ID requirement. Remove duplicate code, complete lifecycle
  and compatibility coverage and measure the combined CI cost.
- [x] **Q87.3a — Run commands.** Submit immutable requests, look up
  processes and wait with optional inline output. Exercise deadlines,
  retained repeats and refusal of stale starts (PROC-2, PROC-6, PROC-9,
  PROC-12, SEC-5).
- [x] **Q87.3b.1 — Manage processes.** List and filter processes in pages,
  request stops and remove finished records (PROC-2, PROC-5, OPS-6, CONN-4).
- [x] **Q87.3b.2 — Read captured output.** Read stdout and stderr by byte
  offset with bounded memory. Expose the end offset before iteration so
  callers can detect a shorter retry after an interrupted read (PROC-3).
- [x] **Q87.3c.1 — Classify communication failures.** Distinguish transient
  interruptions from malformed replies and HTTP errors (PROC-2, REL-4).
- [x] **Q87.3c.2 — Isolate captured output failures.** Preserve a verified
  outcome and healthy stream when its sibling is malformed (PROC-3).
- [x] **Q87.3c.3 — Recover commands.** Migrate the example command workflow.
  Check uncertain submissions and recovery after restart (PROC-2, REL-4).
  Try the framework's command workflow through the installed wheel.
- [x] **Q87.4a — Inspect files.** Read metadata, directory space and
  file checksums through the installed wheel (FILE-1, OPS-8).
- [x] **Q87.4b — Manage directories.** List entries, create directories
  including exclusive creation, and remove artifacts (FILE-1, FILE-3,
  FILE-5). Keep in-place cleaning separate under M7.20.
- [x] **Q87.4c — Read files.** Stream a bounded snapshot and resume from
  a byte offset (FILE-1, FILE-2). See the [hosted read measurements](experiments/2026-12-python-file-reads.md).
- [x] **Q87.4d — Upload files.** Verify size and digest and leave retry
  decisions to the caller (FILE-1, FILE-2). See the
  [hosted upload measurements](experiments/2026-12-python-file-writes.md).
- [x] **Q87.4e — Collect archives.** Stream a directory archive from the
  beginning (FILE-4). See the
  [hosted archive measurements](experiments/2026-12-python-archives.md).
- [x] **Q87.4f — Migrate transfers.** Exercise the example and framework
  file workflow through the installed wheel and measure the CI cost
  (FILE-1 to FILE-5). See the
  [hosted workflow measurements](experiments/2026-12-python-file-workflow.md).
- [x] **Q87.5.1 — Follow captured output.** Stream stdout and stderr
  with heartbeats, resume by offset and interrupt a blocked reader
  (PROC-4, LOG-1, LOG-3, CONN-4). See the
  [hosted live output measurements](experiments/2026-12-python-live-output.md).
- [x] **Q87.5.2.1 — Collect application logs.** Record baselines and
  exercise interrupted streams, rotation and complete cursor groups
  (LOG-2 to LOG-4). See the
  [hosted collection measurements](experiments/2026-12-python-log-collection.md).
- [x] **Q87.5.2.2 — Follow application logs continuously** (LOG-2 to LOG-4).
  Observe an append-only event file while a command runs, resume after
  a disconnect and verify independent process control during observation.
  See the [hosted live log measurements](experiments/2026-12-python-live-logs.md).
- [x] **Q87.5.3 — Migrate live collection.** Use the installed wheel in
  the example controller. Preserve independent recovery and final log
  collection deadlines (PROC-4, LOG-1 to LOG-4).
- [x] **Q87.5a.1 — Evaluate a local workload.** Run the
  [standalone example](workload-events.md#local-workload-example), check
  shared fixtures in Go and Python and verify the generated artifact
  independently (QA-1, ADR 0055).
- [x] **Q87.5a.2a — Run a workload remotely.** Deploy the executor
  with the installed wheel, enforce a controller deadline and collect
  final events and artifacts (PROC-2, PROC-5, PROC-6, FILE-1, FILE-5, QA-1).
- [x] **Q87.5a.2b.1 — Collect live workload evidence.** Validate
  incremental records, resume from saved batches and verify the handoff
  to final collection with the installed wheel (LOG-2 to LOG-4, QA-1).
- [x] **Q87.5a.2b.2 — Deliver workload callbacks.** Integrate the
  collector into `run_remote()`. Deliver ordered events with identity
  and phase. Isolate callback failures and slow consumers from supervision
  and report delivery separately. Prove a live callback can write
  a marker through the same installed client before process exit using
  a bounded harness gate. Prevent stale callbacks and the final drain
  from issuing grants (LOG-2 to LOG-4, FILE-1, CONN-4, QA-1).
- [x] **Q87.5a.2c — Simulate a planned disconnect.** Demonstrate
  [dynamic authorization](workload-events.md#planned-disconnects)
  and recovery with a simulated outage. Cover denial, late or repeated
  requests, ambiguous acknowledgment and worker loss. Keep scheduling
  and power controls outside the agent (Q100, ADR 0056, QA-1).
- [x] **Q87.6a — Qualify the installed client.** Document worker lifetime,
  map the [HTTP operations](../api/openapi.yaml) to installed-wheel cases
  and check the mapping for drift (QA-1). Verify inspection and stop
  during waits and open streams on one client. Terminate a worker abruptly
  and verify sibling clients continue and remote work stays tracked (CONN-4).
- [x] **Q87.6b — Qualify workload recovery.** Exercise the
  [workload scenarios](workload-events.md#qualification-against-a-real-agent)
  for normal completion, stream interruption and agent restart against
  a real agent (LOG-3, REL-4, PROC-2).
- [x] **Q87.6c — Qualify workload failure reporting.** Exercise independent
  deadlines, crashes and incomplete evidence against a real agent
  (PROC-2, PROC-5, PROC-6).

### Remaining machine and launcher work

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
- Repeat the portable workflow and service recovery on Ubuntu x86-64.
  On ARM64 use an account in two groups to exercise the two upload
  ownership cases skipped in the [portable run](experiments/2026-12-ubuntu-arm64-bundle.md).
- Verify output continuity and the final outcome of a command lasting
  more than a day across reconnect, agent restart and an age sweep
  (PROC-4). Have one authenticated client wait while another stops
  a command (CONN-4).
- Before shared deployment, exercise the controller's assignment policy
  after a lost start reply. Reassign the address to another trusted
  target and verify the retry cannot start work there. Check authorized credential
  renewal separately (SEC-5, Q79).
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
- Check containment for Linux desktop and recovery launches separately
  (Q51).
- The script interpreter in a recovery environment (Q44).
- [ ] **First deployment with retained state** (Q67.5c, ADR 0021).
  Complete the [state compatibility checklist](state-compatibility.md)
  before deploying. Record the immutable release, revision, formats,
  fixture directories and verification results here. Until then the
  development baselines can change through review.

## M8. Self-update
- **Prototype first:** the handover under a systemd unit and under the
  launcher, and how to transfer exclusive state ownership during fallback
  (Q34, Q66). Under a systemd unit a stand-in has been measured
  ([experiments/2026-12-systemd-unit.md](experiments/2026-12-systemd-unit.md)):
  the handover as designed does not complete there, and Q66 lists what
  does.
- Version upload and storage, self-check role.
- Switch to the pinned release between jobs. Test busy refusal in both
  directions for active or uncertain work, including a start racing the
  idle check. Verify no switch is queued and no new command can slip into
  handover or automatic fallback.
  Before rolling out pin B, test A → B → A directly with the previous
  controller pin A, including skipped releases. Finish work on B, revert to
  A and restart. Check that retained outcomes are readable and repeating
  a retained request returns the same process without executing it again
  (Q97, Q98, [ADR 0013](adr/0013-self-update.md)).
  Exercise each pin's Python client against the opposite agent for the
  [guaranteed recovery operations](adr/0054-python-client.md#version-checks-and-recovery).
- Fixed entry path that starts the current version.
- **Spike first:** handing over the listening port on Windows.

## M9. Startup notification
Until it exists a controller learns of a restart by asking the agent.
- Startup command and startup notification with retry (CONN-2, CONN-3,
  CONN-5). Decide how the receiver distinguishes a retry after
  a lost reply from another agent start during the same boot. Test both.
- **Decide first:** which CA verifies the remote service (Q43).
- A record of the previous agent start, and of the processes not yet
  reported as interrupted.

## M10. Release readiness
- OpenAPI document complete and published.
- Command-line client.
- [x] **M10.1** Assemble and validate the wheel and three target binaries
  from one identifier and revision ([ADR 0054](adr/0054-python-client.md#packaging-and-release)).
- [x] **M10.2a** Exercise the assembled files on one native host. Verify
  the installed wheel and each serving agent against the controller pin.
- [x] **M10.2b** Qualify one assembly across all hosted target and
  Python combinations, with independent integrity checks after transfer.
- [x] **M10.3a** Queue main builds and require a single CI result.
- [x] **M10.3b** Publish and retain the qualified files through release CI.
- [x] **M10.4a** [Rehearse a clean installation](experiments/2026-12-installation.md)
  on Ubuntu ARM64 without a checkout. Verify the published agent and
  wheel pin, mutual TLS, output and recovery after a lost reply.
- [x] **M10.4b** The [installation workflow](../.github/workflows/verify-installation.yml)
  at `ef2e883` verified [v0.1.3](https://github.com/bhilton/remote-agent/actions/runs/52787862293)
  and [v0.1.4](https://github.com/bhilton/remote-agent/actions/runs/52788957576).
  Both runs passed installation, command recovery and teardown on
  Ubuntu 24.04 (x86-64 and ARM64) and Windows Server 2022 x86-64.
- macOS: what is weaker there, documented (PLAT-2).
- License (Q20).

### Developer commands

- [x] Add a root Makefile with discoverable targets for building,
  formatting, checking, testing, race detection and installed-wheel
  integration on Linux and macOS. Keep checks usable without rewriting
  sources. Explain prerequisites and which checks need a clean checkout.
- [x] Use the same targets for equivalent Linux CI steps. Preserve the
  existing coverage and Python version selection. Keep Windows commands
  independent of Make. Leave runner setup, privileged tests, release
  qualification and publication in the workflow.

### Documentation review

Start from the 131 tracked Markdown paths at `ef2e883`, including hidden
instructions, nested READMEs and the `CLAUDE.md` symlink. For each file,
identify the reader and the task or evidence it uniquely supports.
Check references before moving or removing material.

- [x] **DOC-1 — Entry points.** Route readers from the [README](../README.md)
  to the published trial, deployment, Python integration and development.
  Show the controller, target, account privileges and storage boundaries.
- [x] **DOC-2a — Deployment.** Separate [deployment procedures](operations.md)
  from the [configuration reference](configuration.md). Verify service
  accounts, storage, trust boundaries and initial readiness.
- [x] **DOC-2b — Maintenance and recovery.** Cover credential rotation
  and removal, storage limits, evidence loss, troubleshooting and recovery.
- [x] **DOC-3a — First Python command and recovery.** Install the published
  wheel, check the target and [recover after worker loss](../python/README.md#recover-after-worker-termination).
- [x] **DOC-3b — Files, streaming and evidence.** Review client recipes for
  transfers, live output and logs. Distinguish example controller policy
  from client guarantees.
- [x] **DOC-3c — Workload integration.** Review the workload example, event
  handling, callbacks and planned disconnects. Keep scheduling and recovery
  policy in the framework.
- [x] **DOC-4a — Architecture.** Explain command lifetimes across
  disconnects, agent restarts and reboots, including the limits of recovery.
- [x] **DOC-4b — HTTP integration.** Show command execution, lost reply
  recovery and stream checkpoints in the [HTTP guide](api.md). Keep
  [OpenAPI](../api/openapi.yaml) authoritative for shipped endpoints.
- [x] **DOC-5a — Development and testing.** Verify local commands, the
  [portable suite](../acceptance/bundle/README.md) and the readers for
  [historical fixtures](state-compatibility.md).
- [x] **DOC-5b — Maintenance.** Verify dependency review and release
  procedures against the scripts and hosted workflows.
- [x] **DOC-5c — Coding agents.** Review agent instructions and skills
  against the development workflow and project conventions.
- [ ] **DOC-6 — Requirements and history.** Consolidate status summaries,
  reconcile open questions and retire resolved checklists. Preserve
  unique decisions, measurements and reproduction steps.
- [ ] **Final audit.** Reconcile the baseline with the current tracked
  files. Verify links, anchors, diagrams and examples from their stated
  starting points. Walk through the result as an operator, framework
  developer, contributor and maintainer.
