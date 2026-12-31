# remote-agent design

> Requirements include planned capabilities. See the [roadmap](plan.md)
> for implementation and qualification status and [OpenAPI](../api/openapi.yaml)
> for shipped endpoints.
> In requirements, **must** is required, **should** is strongly preferred and
> **may** is optional.

## 1. Goals
A small, fast agent that runs on a system under test (SUT). It lets remote
systems run and supervise processes on the SUT, follow their logs and manage
files, and it keeps useful evidence when the SUT hangs, crashes or reboots.

## 2. Non-goals
- Resuming or re-running work after a reboot. That belongs to the remote
  system ([ADR 0003](adr/0003-single-process-no-resume.md)).
- Per-client ownership of processes or roles
  ([ADR 0007](adr/0007-every-authenticated-client-has-full-access.md)).
- Interactive input to a process (stdin or a terminal driven from the remote
  side).
- Running a process as a user other than the agent's own.
- Per-process resource limits or priorities. Only a few processes run at once.
- Fetching test content for a workload. Workloads download what they need
  directly, for example from an artifact repository.
- Copying or moving files within the SUT. Workloads use the operating
  system's own tools.
- _More TBD (see Q19)._

## 3. Requirements

### 3.1 Process execution
- **PROC-1** Remote systems must be able to issue commands that run on the SUT.
- **PROC-2** Every command must be tracked so that the outcome of its process
  is known.
- **PROC-3** A process must be able to have its stdout and stderr recorded.
  Recording is optional per process.
- **PROC-4** Long-running processes (longer than one day) must be supported.
- **PROC-5** A running process must be interruptible. An interrupt sends a
  graceful stop request first, then force-kills the whole process tree after a
  per-process grace period. With `process_group` tracking, this guarantee
  covers only members of the original group ([ADR 0051](adr/0051-linux-command-containment.md)).
- **PROC-6** Processes must support deadlines and timeouts. A process that
  passes its deadline is stopped with the same scope and grace period
  as an interrupt (PROC-5). For both stops and deadlines, retain the
  command's own exit code even if children require force. Omit the code
  when the runner forced the command to end or cannot distinguish its
  status from that forced exit ([ADR 0014](adr/0014-stopping-a-process.md)).
- **PROC-7** On Windows, the agent must be able to run elevated in a logged-in
  user's interactive desktop session so that the processes it starts can show
  a GUI. An optional launcher provides this
  ([ADR 0006](adr/0006-windows-session-launcher-is-optional-component.md)).
- **PROC-8** On Linux, processes must be able to run attached to the logged-in
  desktop session. The agent is started inside that session, so Linux needs no
  launcher.
- **PROC-9** A client can wait for completion without polling at short
  intervals. Under normal conditions a waiting client learns the outcome
  within one second of `finished_at`, including time spent recording it.
  Storage stalls, scheduling delays and slow communication can extend
  that interval
  ([ADR 0016](adr/0016-waiting-for-completion.md)).
- **PROC-10** A command may be given as shell text of any length, including
  redirection and pipes. The agent must pass it to the operating system's
  shell unparsed, by way of a script file. Windows scripts require an
  absolute drive-letter working directory, whether supplied or inherited
  ([ADR 0017](adr/0017-commands-as-script-or-argument-list.md)).
- **PROC-11** When a command exits, processes it started that are still
  running within the containment boundary of PROC-5 must be stopped by
  default. Children outside a tracked process group escape cleanup and
  counting. The client may ask per process to keep leftovers on normal exit
  ([ADR 0018](adr/0018-leftover-child-processes.md)).
- **PROC-12** A client must be able to run a short command and get its
  outcome and its captured output in one request. The command is tracked
  like every other (PROC-2). Start and lookup share the response options in
  [ADR 0043](adr/0043-wait-and-output-on-start.md).

### 3.2 Connectivity and startup
- **CONN-1** The agent is primarily passive: it listens, and remote systems
  connect to it ([ADR 0001](adr/0001-agent-listens-for-inbound-connections.md)).
- **CONN-2** When the agent starts, including after a reboot, it must be able
  to notify a configured remote service that it is running. The notification
  is an HTTPS POST with a JSON body to a configured URL. It is retried until
  the network is up and is sent once per agent start.
- **CONN-3** The agent must be able to run a configured command at startup and
  include its result in that notification (for example a script that gathers
  hardware and software information). The command has a configurable time
  limit (60 seconds by default) and its captured output is capped. If it fails
  or times out, the notification is still sent and says so.
- **CONN-4** Several clients may be connected at once, although one at a time
  is the normal case. Every authenticated client can see and interrupt every
  process ([ADR 0007](adr/0007-every-authenticated-client-has-full-access.md)).
- **CONN-5** The agent presents its own certificate to the remote service when
  it sends the notification.

### 3.3 Log access
- **LOG-1** Remote access to a process's stdout and stderr must be efficient.
- **LOG-2** The same access must work for an arbitrary set of log files that
  the process writes.
- **LOG-3** Log access should be event based and resilient to network
  interruptions.
- **LOG-4** Following logs must handle rotated files, files that do not exist
  yet, and glob patterns.

### 3.4 File access
- **FILE-1** Efficient remote file operations (create, read, update, delete)
  must be supported.
- **FILE-2** Downloads from the SUT can be very large (crash dumps, images,
  logs) and must be resumable. Uploads to the SUT are normally small.
- **FILE-3** Directory listing, recursive delete, and pulling a directory tree
  to the remote system must be supported.
- **FILE-4** Downloading a directory as a single archive should be supported.
  A controller can select whole subtrees, individual names and pattern
  matches together, with optional exclusions ([ADR 0032](adr/0032-file-access.md)).
- **FILE-5** A controller must be able to start with a fresh directory or
  empty an existing directory in place while preserving its permissions.
  This lets a test reuse a provisioned path without inheriting old inputs
  or losing the access granted to that directory.

### 3.5 Reliability and recovery
- **REL-1** If the system hangs or reboots, the agent must preserve as much
  evidence of the process as possible. Evidence is best-effort capture on
  local disk ([ADR 0004](adr/0004-evidence-is-best-effort-on-disk.md)).
- **REL-2** After a reboot, preserve a tracked process's recorded final
  outcome, including one recorded during shutdown. If its runner is gone
  and no final outcome is recorded, report the process as interrupted.
  The agent never resumes or re-runs the command
  ([ADR 0003](adr/0003-single-process-no-resume.md)).
- **REL-3** The agent must work with whatever restarts it after a reboot: a
  service, a cron `@reboot` entry or a similar mechanism.
- **REL-4** When only the agent restarts, a tracked process must keep
  running and the restarted agent must pick it up again. An example is the
  operating system stopping and respawning the agent around hibernation
  ([ADR 0003](adr/0003-single-process-no-resume.md),
  [ADR 0009](adr/0009-per-process-runner.md)).

### 3.6 Performance
- **PERF-1** The agent must be performant and lightweight so that it does not
  interfere with running tests. There are no hard targets for idle memory,
  CPU or binary size.
  [ADR 0044](adr/0044-performance-measurements.md) defines the evidence
  needed to set targets on representative machines. The single-host
  experiment compares transfers over reused developer-mode and mutual TLS
  connections. It measures fresh authenticated requests and credential
  loading separately. Hosted results are provisional in both modes.

### 3.7 Platforms and privileges
- **PLAT-1** Must run on Windows and Linux. The baseline is Windows 10 on
  x86-64 and Ubuntu 24.04 on x86-64 and ARM64. Windows on ARM64 is not in
  scope for now.
- **PLAT-2** Should run on macOS, as best effort. No system under test is a
  Mac; macOS matters because the agent is developed on it. A design may use
  what only Linux or only Windows has and fall back to something weaker on
  macOS.
- **PLAT-3** Must run in Windows safe mode with networking, with as much
  functionality as possible. The launcher service must be registered so that
  it starts in safe mode.
- **PLAT-4** Must run in a standard Linux recovery environment as well as in
  the installed operating system, from the same persistent volume.
- **PRIV-1** Must run either as a standard user or as a system account/root.
  The typical deployment grants full permissions because of the tests it runs.
  The headless Linux system service defaults to root and permits an account
  override ([ADR 0048](adr/0048-headless-linux-service.md)).

### 3.8 Operability
- **OPS-1** May be installed as a service. Must also work without being one.
  The headless Linux systemd unit can be enabled at boot under
  `multi-user.target`. It starts after `network.target` and uses
  `Restart=on-failure` with `RestartSec=5s` to retry failed starts and
  recover from crashes. An intentional service stop leaves it stopped
  ([ADR 0048](adr/0048-headless-linux-service.md)).
- **OPS-2** Must support self-update, including updates initiated by a
  separate host system. The host pushes the new version through the agent's
  API. The controller can pin an older or newer release. The agent starts
  the selected release and automatically restores the previously running
  version if the selected one does not come up
  ([ADR 0013](adr/0013-self-update.md)). The controller verifies the pin before
  each job. Upgrades and rollbacks require an idle agent. If tracked work
  is active or its liveness is uncertain, return busy without queuing a switch.
- **OPS-3** Must produce clean, flexible structured logs of its own activity,
  suitable for external log analytics services
  ([ADR 0020](adr/0020-agent-log.md)).
- **OPS-4** Must be able to run from a volume other than the operating system
  volume, so that the agent survives a reimage of the OS.
  The headless Linux unit uses conventional local paths. A systemd
  drop-in can select a persistent binary and configuration and declare
  their mount dependencies ([ADR 0048](adr/0048-headless-linux-service.md)).
  Deployments that depend on persistent state must verify the exact
  mount, its independently provisioned identity and writable mount
  options before executing the agent in either environment. Leave the
  service down when verification fails or is uncertain.
  When Ubuntu can boot without the cache, make the mount optional
  for OS startup and mandatory for the agent. Check it on each
  service start (ADR 0048).
- **OPS-5** Binaries, configuration with credentials, and state must live in
  separately configurable locations, so that binaries can be updated while
  configuration and credentials carry over
  ([ADR 0010](adr/0010-storage-layout.md)). State normally lives on the
  operating system volume, which is faster to write than the persistent
  volume.
- **OPS-6** Cleanup of process records and captured output is normally
  requested by the client. A configurable age limit is the backstop. The agent
  does not detect reimages; the remote system clears state explicitly when it
  wants a clean start.
- **OPS-7** All settings come from one configuration file that is named on
  the command line, so that whatever starts the agent decides which
  configuration it uses ([ADR 0019](adr/0019-configuration.md)).
- **OPS-8** A controller must be able to distinguish serving lifetimes
  ([ADR 0053](adr/0053-serving-instance-identity.md)) and inspect the agent's OS release,
  execution account, elevation, working, state and temporary directories,
  selected containment and its startup availability. It must be able to
  query the capacity and available bytes the OS reports to the agent
  account for a directory without launching a command
  ([ADR 0050](adr/0050-target-inspection.md), [ADR 0051](adr/0051-linux-command-containment.md)).

### 3.9 Security
- **SEC-1** Authentication and encryption must be on by default
  ([ADR 0002](adr/0002-secure-by-default-with-developer-mode.md)).
- **SEC-2** A developer mode must make it easy to turn both off for local
  testing.
- **SEC-3** In developer mode the agent must listen only on the loopback
  address by default.
- **SEC-4** Credentials must be loadable from files that a provisioning step
  places on the SUT.
- **SEC-5** Authentication uses mutual TLS
  ([ADR 0008](adr/0008-mutual-tls.md)).
- **SEC-6** Certificates are renewed by replacing the files. The agent must
  load the new ones without a restart. A replaced file applies to
  connections that are opened from then on
  ([ADR 0041](adr/0041-replaced-certificates-apply-to-new-connections.md)).
- **SEC-7** Agent certificates and client certificates come from two different
  CAs, so an agent's certificate can never be used to control another agent.
- **SEC-8** Outside developer mode, the agent must refuse to start unless
  mutual TLS is completely configured. It must never fall back to serving
  without authentication ([ADR 0019](adr/0019-configuration.md)).
- **SEC-9** A web page in a browser must not be able to use the agent,
  also where the agent asks for no credentials
  ([ADR 0034](adr/0034-requests-from-a-browser.md)).

### 3.10 Implementation and quality
- **IMPL-1** The implementation language is Go
  ([ADR 0011](adr/0011-implementation-language-go.md)).
- **QA-1** An acceptance suite must cover every promised contract.

## 4. Architecture

The [supervision guide](architecture.md) follows a command from submission
through recovery. The [HTTP guide](api.md) shows the exchanges.
[OpenAPI](../api/openapi.yaml) defines the shipped wire contract.

### Agent, runner and persistent state

A [single agent](adr/0003-single-process-no-resume.md) serves requests.
Each command has a [dedicated runner](adr/0009-per-process-runner.md)
that starts it, enforces its deadline, handles stops and records the
outcome. [Detaching the runner](adr/0025-detaching-the-runner.md) lets
the agent restart without ending the command (REL-4).

Three independent observations govern recovery.

| Observation | What it establishes |
| --- | --- |
| [Agent lock](adr/0049-state-ownership.md) | One agent owns a state location. Acquire it before opening logs or process records or fail startup. Runners never inherit it. |
| [Runner lock](adr/0029-runner-lock-and-control-files.md) | A runner holds its lock for its lifetime. The agent must acquire it before settling abandoned work. A PID cannot establish liveness. |
| [Process records](adr/0004-evidence-is-best-effort-on-disk.md) | After reboot, preserve any recorded final outcome, including one written during shutdown. If the runner is gone without one, report interruption even if the start record is missing. Never rerun automatically (REL-2). |

Flush process events synchronously. A readable outcome alone cannot prove
the flush succeeded. Isolate partial journal writes so later outcomes
remain recoverable. Damaged evidence can still prevent safe cleanup.
[Retention](adr/0030-removing-processes.md) allows explicit removal and
defaults to a 30-day backstop, subject to recovery protections.

Keep [binaries, configuration and state](adr/0010-storage-layout.md)
separate. The agent takes a [JSON configuration](adr/0019-configuration.md)
and selects developer mode on the command line. See the
[configuration reference](configuration.md) for settings and the
[rotating agent log](adr/0020-agent-log.md) for diagnostics.

Normal and rescue installations use independent persistent state and
request indexes. After exclusive handoff, rescue can collect accessible
evidence through the file API. Reconcile outcomes with the original
process API. Leave unresolved work uncertain and authorize rescue
commands separately ([recovery procedure](recovery.md), OPS-4, SEC-5).

### Command execution, containment and recovery

**Submission.** Reject unknown request fields. [Publish the prepared
directory](adr/0027-start-requests.md#publishing-a-request-q672) by rename
before execution, recording the request ID or explicit anonymity. Only
the runner checks the [selected release](adr/0009-per-process-runner.md#runner-release-q674)
against its build. This internal attribution determines neither request
identity nor liveness. See [script encoding](adr/0026-script-files.md)
and [start requests](adr/0027-start-requests.md) for interpreter, working
directory and environment rules.

**Replay.** Resolve a retained request before applying new-command checks.
The same ID and request recover the original process while the intended
target retains the record. Different content returns `request_id_reused`.
Reserve readable IDs even when other fields are damaged. If the request
matches but the process cannot be read, return `internal` without
executing it again (PROC-2).

**Admission.** These conditions block every new command, including anonymous
starts. Diagnostics, management of readable processes and unambiguous
repeats remain available. Incomplete request recovery takes precedence.

| Condition | Refusal | When execution can resume |
| --- | --- | --- |
| [Published identities cannot all be accounted for](adr/0027-start-requests.md#incomplete-request-recovery-q671) | `503 request_index_incomplete` | Repair and restart. Protect unresolved records against deletion and expiry. |
| [Linux cgroup startup probe failed](adr/0051-linux-command-containment.md) | `503 containment_unavailable` | Repair and restart. Never fall back to weaker containment. |
| [Abandoned Linux work may remain](adr/0052-linux-cgroup-recovery.md) | `503 cleanup_unconfirmed` | Automatically after verified cleanup or intentional release. Recheck at admission even after a positive readiness response. |

**Containment.** Linux defaults to cgroups in normal mode and process
groups in developer mode. Explicit configuration wins. Warn on process
groups because descendants can escape them. Windows uses job objects
and macOS uses process groups ([ADR 0014](adr/0014-stopping-a-process.md)).
The shipped systemd unit delegates cgroups and signals only the agent
on unit stop ([ADR 0040](adr/0040-unit-file-keeps-runners-alive.md)).
The [Windows desktop launcher](adr/0006-windows-session-launcher-is-optional-component.md)
is planned under M7.

**Cleanup.** The runner records independent ownership before cgroup
execution. A placement failure known to precede execution yields
`start_failed` and retains the accepted ID. The start request sets
[deadlines, grace and leftover policy](adr/0031-stop-deadline-and-leftover-contract.md).
Only recorded ordinary exit with `keep` permits intentional release.
Commit release under the runner lock.

Report cleanup separately from the command outcome. Waiters can learn
the outcome while cleanup is still uncertain. Recover verified abandoned
groups across restarts even without a client read or age sweep. Protect
unresolved history and refuse deletion with `409 cleanup_unconfirmed`.
Healthy concurrent commands can continue. Under the [idle switch
policy](adr/0013-self-update.md), possible abandoned work blocks a
switch, but released children and empty directories awaiting removal
do not.

### Transport, trust and target identity

Use [HTTP/1.1](adr/0037-http-1-1-only.md) in both modes. The
[versioned API](adr/0012-http-api.md) uses JSON for control and streams
for data. Apply [browser protections](adr/0034-requests-from-a-browser.md)
even in developer mode. [Header and idle limits](adr/0042-connections-have-an-idle-limit-only.md)
allow long waits and transfers. The agent imposes no whole-request
timeout, stalled-transfer cutoff or open-connection cap.

With [mutual TLS](adr/0008-mutual-tls.md), each peer checks the other
chain against its own clock. The agent reads credentials on each
handshake and disables session resumption. A credential load failure
ends that handshake. [Replacement](adr/0041-replaced-certificates-apply-to-new-connections.md)
affects new connections. To cut off existing clients as well, replace
the client CA and restart the agent.

The framework must establish that the assigned target still owns the
address before retrying or resuming. Another trusted agent could answer.
Stop if assignment is uncertain. A [boot ID](adr/0023-boot-identity-and-boot-mode.md)
identifies a kernel session. An [instance ID](adr/0053-serving-instance-identity.md)
identifies one serving lifetime across reconnects and credential renewal.
Bind a command to the inspected instance at construction. Never refresh
that ID during replay. A refusal cannot rule out execution of an earlier
attempt.

### Files, captured output and log following

The controller keeps exclusive access to the workspace throughout
cleanup and staging. It stops writers and keeps all other work out.
The agent holds no persistent workspace lease. [File operations](adr/0032-file-access.md)
use absolute target paths and refuse root removal. The planned in-place
cleanup also refuses linked roots and unsafe traversal. Stage uploads beside
the destination without exposing unfinished bytes through the requested
name or a dangling link. Publish with one rename. Failure can follow
publication, so the caller owns retry decisions.

[Captured output](adr/0005-processes-write-output-directly-to-files.md)
goes directly to files. File size cannot prove that capture was complete.
Choose the recovery position by stream type.

| Stream | Recovery rule |
| --- | --- |
| [Captured output](adr/0028-output-by-offset.md) | Output can grow. Resume each stream from the number of payload bytes retained. For framed output, count only complete data frames. |
| Regular file | A finite read fixes its range at open. Keep the source stable, check the absolute end before appending and resume from the bytes retained. |
| Directory archive | Keep the source stable, consume the tar stream to completion and verify required members. Restart interrupted collection from the beginning. |
| [Application logs](adr/0033-following-files.md) | Save each opaque cursor with its complete batch, including file changes and errors. Ordering is per file. Resume from the last committed cursor. |

Log following polls by file identity. A name present only between polls
can go unseen. Compare up to 256 preceding bytes in the same read that
asks for new data, including on resume. Pending positions for identities
that cannot be opened or verified count toward
the 256-file limit and travel with the cursor. Continuous following
retries them at the polling interval. One-shot collection can reuse
drained slots in at most one extra delivery pass and reports skipped
identities still unaccounted for at the committed cursor.

[Heartbeats](adr/0046-live-stream-heartbeats.md) frame live output or
repeat a quiet log cursor. Allow for scheduling delays in read timeouts.

### Supported Python client

The [typed synchronous client](../python/README.md) exposes the agent
contract over mutual TLS. [ADR 0054](adr/0054-python-client.md) defines
the interface and compatibility guarantees. Threads in a worker can
share one client. Inspection and stop remain available during waits and
open streams. Losing a worker leaves its commands tracked and accessible
to sibling clients.

- **Version and identity.** The framework checks a fresh inspection against
  an explicit exact pin before preparing a workspace and after a transition.
  The client never gates calls implicitly. Missing readiness information
  stays unknown. Across the actual previous and new controller pins,
  preserve [identification, diagnostics, stop and evidence reads](adr/0054-python-client.md#version-checks-and-recovery)
  in both directions, even across skipped releases. M8 adds idle release
  switching. Do not assume general interoperability during a mismatch.
- **Control.** The caller controls reuse, timeouts and explicit retries.
  Distinguish transient communication failures from HTTP errors and
  malformed replies. A wait may return unfinished work. A stop returns
  a snapshot. Observe the outcome before removal. Continue paged lists
  from the returned position even after an empty page.
- **Evidence.** Preserve the verified process and healthy stream if the
  other capture is invalid (`InvalidOutput`). Contradictory capture modes
  remain protocol errors. Cancel a blocked reader independently of the
  command. Reject incomplete log baselines. Settle pending writes before
  draining from the saved cursor. Only normal exhaustion confirms the
  drain completed.
- **Transfers.** Stream finite reads with bounded memory. Verify the size
  and SHA-256 of an upload against the bytes sent. A checksum can take
  a full file read without progress messages. Its request can have a
  longer timeout without changing concurrent operations.

### Framework and workload responsibilities

The [example controller](../examples/controller/README.md) owns retry
budgets, local publication and evidence storage. It validates request
and process identity on recovery. Once identified, recover by process
ID and byte offset. Keep the outcome separate from each stream's
completeness. [ADR 0045](adr/0045-first-controller.md) describes default
and live collection, including recovery from a lost reply.

The [workload example](workload-events.md) keeps event semantics outside
the agent. Applications manage subprocess timeouts. The controller bounds
the task on its own clock and can request a stop or escalate externally.
Append-only events may lag execution, so event-based watchdogs are best
effort. Subprocesses can proceed without per-launch approval.

The framework validates complete records, carries partial records across
reconnects and delivers optional callbacks in order independently of
supervision and evidence collection. Report delivery failures separately
and finish callback work before returning ([ADR 0055](adr/0055-workload-example.md)).

A live event alone cannot authorize a control write. For a
[planned disconnect](adr/0056-expected-disconnects.md), coordinate active
tasks, reserve the device against new work and register a bounded allowance
before acknowledging through a file. Keep the task deadline active.
Verify recovery for that attempt and transition independently of the
task verdict before releasing the device. Resuming ordinary monitoring
alone is insufficient.

## 5. Testing strategy

QA-1 requires acceptance coverage for every promised contract. Test the
agent through its public API and documented files. The [plan](plan.md)
tracks what has been demonstrated and what still needs qualification.

### Single-host acceptance (Stage 1)

The [Go suite](adr/0015-acceptance-testing.md) builds and runs a real
agent against temporary state. Exercise process control, output, log
rotation and resume, file operations and recovery after agent loss.
Use separate test CAs. Run representative transport-sensitive cases in
both modes and mode-specific cases where they apply. Simulated boot
changes require developer mode ([harness design](adr/0022-acceptance-harness.md)).

- Verify a restart from a changed listen record belonging to the launched
  process and a start time matching the API. PIDs can be reused. Confirm
  [runner lock release](experiments/2026-12-runner-exit.md) before testing
  recovery from runner loss.
- At the same HTTPS address, exercise both an accepted request and one
  that never arrived. Cover restart, credential renewal, configured
  recovery and independent state. Count executions outside both state
  directories because neither index can describe the other's history
  ([ADR 0053](adr/0053-serving-instance-identity.md)).
- Exercise the installed wheel with an independent consumer and the
  examples. Verify concurrent control, worker isolation and recovery
  after both connection loss and agent replacement. Check progress
  during downtime and delivery after reconnection while the command
  still runs. Verify local workload evidence before remote collection,
  independent executor and controller deadlines, and abnormal exits.
  Incomplete evidence can neither establish success nor erase an
  explicit failure ([workload qualification](workload-events.md#qualification-against-a-real-agent)).

### Hosted CI and release qualification

[CI](../.github/workflows/ci.yml) runs native tests on Ubuntu x86-64 and
ARM64 and on Windows x86-64. It builds and vets macOS ARM64. Run macOS
tests locally. See [development commands](../README.md#development) and
[dependency checks](adr/0024-dependencies-and-cgo.md).

On both Ubuntu architectures, test [delegated containment](adr/0051-linux-command-containment.md)
as root and an ordinary user. Cover children in the original group, a
new group and a new session. Exercise graceful and forced stops, zero
grace, deadlines, cleanup, intentional retention and runner loss while
unrelated commands survive. Verify refusal and continued management
without delegation and explicit process group selection.

Test the [shipped service](adr/0048-headless-linux-service.md) under both
accounts without supplying delegation or restart policy in the fixture.
Verify command trees, replay, concurrent admission, independent stops
and cleanup across restart, stop and start, and automatic crash recovery.
Check for survivors before teardown ([delegated CI evidence](experiments/2026-12-linux-delegated-ci.md)).

Qualify one assembly of the agent binaries and wheel across the matrix.
Verify each private copy against the expected digest, revision and pin,
including the native target, Python version and serving identity.
The required `check` combines development, assembly, qualification and
shipped-code vulnerability checks. Queue main pushes and verify
[publication](release.md#publish-from-main) separately. The immutable
release must contain the six qualified files at the tested commit.

### Guest qualification (Stage 2)

Run ordinary cases inside the guest from a [portable bundle](../acceptance/bundle/README.md)
built from one clean revision, including the agent, helper, suite,
contract and Linux unit where applicable. Verify the bundle before use.
Privileged service cases are opt-in. Run Python and performance exercises
separately. A host controller owns disruptions that can stop the guest
test process. It records initial state and subsequent observations
outside the guest and confirms assignment and the event independently
of the agent. Loss of contact alone proves neither.

| Evidence | Verdict |
| --- | --- |
| Confirmed event and observed compliance | Pass |
| Confirmed event and observed violation | Fail |
| Known environment problem prevents evaluation | Infrastructure error |
| Insufficient evidence | Inconclusive |

Both stages bound infrastructure waits. Nested operations and retries
share the remaining budget. Allow for slow guests without extending
command deadlines. For disruption, start one recovery budget at the
request, preserve time for cleanup and never repeat an ambiguous action.
Finalize the verdict before separate restoration. In the
[non-return case](experiments/2026-12-ubuntu-nonreturn.md), the controller
can pass its evidence check while the process remains unverified and
REL-2 inconclusive.

The [Ubuntu reboot experiment](experiments/2026-12-ubuntu-reboot.md)
checks environmental prerequisites. Scripted observations and rehearsal
test controller decisions and preparation. For a [real reboot](adr/0047-disruptive-reboot-controller.md),
confirm the original assignment, changed kernel session and original
process through a newly authenticated connection. Distinguish forced
restart from orderly shutdown. The forced case requires interruption
of its gated command. The orderly case also permits exit 143 or 137
for its helper. That expectation never limits which recorded outcomes
the agent preserves (REL-2).

Verify unattended service startup without launching a recovery agent.
Check state ownership, retained output, safe replay and new work.
[Two-guest qualification](recovery-qualification.md) exercises normal
and rescue boots, persistent storage, exclusive handoff, evidence and
repair. It does not establish successful reimaging or physical fallback.

### Deployment qualification

Rehearse [clean installation](installation.md) from published files on
disposable hosts without a checkout. Record the release and example
revision separately. Verify both directions of mutual TLS with evaluation
credentials, platform, identity, readiness, command output, recovery
after a lost reply and teardown. Hosted Windows results cannot qualify
Windows 10. Review [representative measurements](adr/0044-performance-measurements.md)
before setting performance targets.

Publication alone cannot qualify a deployment with retained state.
Before the first such deployment, freeze stored requests, process records
and follow cursors under the [compatibility checklist](state-compatibility.md).
Keep [real producer fixtures](adr/0021-repository-layout-and-client.md#process-compatibility-q675a)
from every deployed revision. Test fingerprints, field and event meanings
and cursor resume independently of the current writer. Version 1 cursors
must survive idle changes on the same machine. New fields must tolerate
being ignored and lost when an older agent reissues the cursor.

### Planned coverage

- [M7](plan.md#m7-real-machines-and-the-launcher) includes remaining
  target checks for hard hangs, hibernation, Windows safe mode and the
  interactive launcher, and safe in-place cleanup.
- [M8](plan.md#m8-self-update) requires idle upgrades and rollbacks,
  busy refusal and automatic fallback with a deliberately broken build.
  Test actual controller pins in both directions, including skipped
  releases, before rollout.
- [M9](plan.md#m9-startup-notification) requires a test listener for the
  startup command result and notification. Distinguish a retried delivery
  from another start in the same boot.

## 6. Open questions
Question numbers are stable. Answered questions move to "Resolved" below.
Q56 to Q69 come from the review after M3
([review-2026-12-after-m3.md](review-2026-12-after-m3.md)), which holds the
evidence for each.

### Connectivity and security
- **Q99.4b** The [storage experiment](experiments/2026-12-recovery-roots.md)
  and [service qualification](experiments/2026-12-rescue-service.md)
  verified recovery across Ubuntu guests with the intended cache mounted.
  The [storage failure experiment](experiments/2026-12-storage-failures.md)
  showed that mount ordering alone can allow unintended startup.
  The [guarded profile](experiments/2026-12-storage-guard.md) prevented
  execution under all four faults and recovered after restoration.
  The [host case](recovery-qualification.md#storage-faults) repeats three
  faults in both environments. Should we also automate detaching the
  cache device (Q99.4b.2b.2b.2)?
  Does the [independent state layout](recovery.md) preserve rescue
  availability, evidence, credentials and installation across reimaging
  and physical boot fallback (PLAT-4, OPS-4, SEC-5, PROC-2, REL-4)?
- **Q4** Is there anything the agent must refuse to do even when fully
  privileged? File requests refuse one thing so far, the removal of a
  file-system root, as a guard against a mistyped path
  ([ADR 0032](adr/0032-file-access.md)). No path is closed to a client.
- **Q43** Startup notification: which CA the agent uses to verify the remote
  service's certificate. ADR 0008 lists the files provisioning places on the
  SUT, and none of them covers this. The system's trust store may be missing
  in a recovery environment (PLAT-4). Needed by M9.

### Process execution

- **Q50** A stop request and a script on Windows. The command interpreter
  ends the program it is running and then goes on with the script, until the
  script ends or the grace period has passed
  ([ADR 0014](adr/0014-stopping-a-process.md)). Is that acceptable, or should
  the runner stop a script in another way, for example by ending the
  interpreter first? Until this is settled a client that needs a script to
  stop at once uses a grace period of zero.
- **Q51** [Ubuntu measurements](experiments/2026-12-linux-process-tree.md)
  show that a child changing process groups survives a stop, a deadline
  and default cleanup after parent exit (PROC-5, PROC-6, PROC-11).
  A [prototype with delegated cgroups](experiments/2026-12-linux-command-cgroups.md)
  contained the children and preserved running work across agent restart
  (Q51.1). [ADR 0051](adr/0051-linux-command-containment.md) settles selection and
  admission. [Recovery measurements](experiments/2026-12-linux-cgroup-recovery.md)
  support [ADR 0052](adr/0052-linux-cgroup-recovery.md).
  The shipped service covers command trees across replacement under
  both accounts (Q51.5b.3b). How will desktop and recovery launches
  provide containment? The controlled permission check does not qualify
  individual standalone installations or these launch environments.
- **Q52** Stopping and the boot identity on Windows are measured on a hosted
  Windows Server machine only. Still to confirm on a real machine: Windows 10
  itself, programs with windows in an interactive desktop session, a standard
  user reading the boot time, hibernation and fast startup
  ([ADR 0014](adr/0014-stopping-a-process.md),
  [ADR 0023](adr/0023-boot-identity-and-boot-mode.md)). Needed by M7,
  together with Q47.
- **Q44** Default script interpreter in a Linux recovery environment
  (PLAT-4), where `bash` may not be installed
  ([ADR 0017](adr/0017-commands-as-script-or-argument-list.md)). Needed by M7.
- **Q47** Detaching the runner on Windows
  ([ADR 0025](adr/0025-detaching-the-runner.md)) is measured on a hosted
  Windows Server machine only. Still to confirm on a real machine: Windows 10
  itself, an agent that the operating system stops (service stop, logoff,
  shutdown), and an agent in an interactive desktop session. Needed by M7.
- **Q49** A script interpreter chosen by the client
  ([ADR 0017](adr/0017-commands-as-script-or-argument-list.md)) is not built.
  The interpreter decides more than the program to start: PowerShell runs a
  script file only when its name ends in `.ps1`. The field therefore has to
  carry the program with its arguments and the file extension, or name one of
  a fixed set of interpreters. Until this is settled a start request with
  `interpreter` is refused as an unknown field.

- **Q72** Runners under the unit file with `KillMode=process`
  ([ADR 0040](adr/0040-unit-file-keeps-runners-alive.md)), beyond a system
  unit that runs the agent as root. In the [Ubuntu ARM64 orderly reboot
  measurement](experiments/2026-12-ubuntu-graceful.md), the agent ran as
  an ordinary user under a transient system unit. Both runner and command
  survived the unit stop. The runner recorded `exited` with code 143
  during shutdown (Q88). Still open are operator control
  after unit stop, a user unit, a desktop session
  (PROC-8, Q62) and real hardware. Needed by M7.
- **Q60** The deadline and a suspended machine. `timeout_seconds` runs on a
  clock that may not advance while the system is suspended or hibernated,
  differently on each operating system
  ([ADR 0014](adr/0014-stopping-a-process.md)). Does the deadline count that
  time?
- **Q62** How should Linux desktop installations support tests that also
  need privileged operations? Many test devices use a regular account
  logged into a graphical desktop with passwordless `sudo`. UI tests need
  access to that live session. PROC-8 places the agent inside the session
  as the desktop user. Which privileged commands the account may run
  depends on the device's sudo policy.

  The [headless system service](adr/0048-headless-linux-service.md) is a
  separate deployment. Setting its account to the desktop user alone
  does not attach it to the graphical session.
- **Q75** Short commands. A controller also runs preparation steps that are
  not tests, such as creating a symbolic link. Decided: every command takes
  the same path, a process directory, a detached runner and a record
  (PROC-2). Several steps in one script are one runner and one record
  (PROC-10). For PROC-12 the start request takes two options, and the
  agent gets no second kind of command and no further endpoint:
  - Start and lookup both accept `wait=finished` with the ordinary
    `timeout` (PROC-9). Expiry returns the current process.
  - Independently, `include_output=true` returns the first 64 KiB per
    captured stream as base64 `data`, even while running. When `more` is
    true, resume at the decoded length. Only the response is bounded.
    Capture is unlimited and best effort (ADR 0005).

  These query options can change on a retry with the same `request_id`.
  Removal stays separate so a lost answer can be recovered
  ([ADR 0043](adr/0043-wait-and-output-on-start.md)).
  [Hosted measurements](experiments/2026-12-perf.md) cover Ubuntu and
  Windows Server. PERF-1 still needs the same measurements on representative
  machines. The hosted Windows image had real-time scanning disabled. A
  start on Windows 10 that costs a large part of a second reopens the one
  path.
  [review-2026-12-simplicity.md](review-2026-12-simplicity.md), section 6,
  holds the measurement and the reasons against a second kind of command.

### Log and file access

- **Q54** Following on Windows is measured on a hosted Windows Server machine
  only. Still to confirm on Windows 10 itself: whether a file that is
  removed while the agent holds it open keeps its name until the agent
  closes it, which would delay a program that creates a new file under that
  name by up to a quarter of a second
  ([ADR 0033](adr/0033-following-files.md)). Needed by M7, together with
  Q52.
- **Q71** File notifications for names. Every look expands every pattern
  and examines every file that matches, four times a second; one follower
  of a pattern over a directory of 20,000 files was measured at a third of
  a processor core on macOS. The [hosted experiment](experiments/2026-12-perf.md)
  measured 2.8 to 3.3 percent of one core for one match among 20,000 entries.
  [ADR 0033](adr/0033-following-files.md) rules notifications out for
  content, partly because Windows reports a write to a file that a program
  keeps open only later, which was taken from documentation and not
  measured. Should the agent watch directories for names that appear and
  change, or expand patterns less often than it reads files? To measure on
  Linux and Windows first: the cost of a look there, and when each system
  reports a write and a rename.
### Update and compatibility
- **Q34** Self-update details to validate in a prototype: the fixed entry
  path that hands over to the current version even on a filesystem without
  symbolic links, and handing over the listening port on Windows.

- **Q66** The handover of [ADR 0013](adr/0013-self-update.md) under
  something that restarts the agent. Measured with a stand-in for the agent
  under systemd 255 ([experiment](experiments/2026-12-systemd-unit.md)):
  under `Type=simple` the handover as designed never completes. When the
  old agent exits, systemd ends the successor. With `Restart=always` it
  then starts an agent of its own from the unit's command; with
  `Restart=no` nothing serves afterwards. Where the successor is out of
  systemd's reach (`KillMode=process`, or a scope of its own) it serves on,
  unsupervised, and with `Restart=always` systemd starts a second agent
  beside it, four times, until the unit counts as failed. What the
  measurements leave open:
  - **`Type=notify`, and the old agent names its successor** with
    `MAINPID=` before it exits. Measured: systemd follows, with no restart.
    The successor has to be started through a process that exits, so that
    it is a child of systemd when it is named; otherwise systemd warns that
    it cannot supervise it, and a later stop of the unit killed it with no
    orderly stop. Costs: the notification protocol in the agent, which is a
    datagram to a socket named in the environment and needs no library; a
    unit of that type as a condition of deployment; the start through an
    intermediate process; and an agent that is not under systemd has to
    skip all of it.
  - **`Type=forking` with a PID file** that the successor rewrites before
    the old agent exits. Measured: systemd follows, and a later stop is
    orderly. Costs: the agent has to be started by a command that exits,
    which it has no mode for, and has to keep a PID file. Measured as root
    only.
  - **systemd performs the switch.** The old agent makes the new version
    current and exits, and `Restart=always` starts it; measured as the
    first row of the experiment, where systemd's own instance served a
    quarter of a second after the exit. Costs: the old agent no longer
    guards the new one, so the fallback of ADR 0013 moves into whatever the
    unit starts (the fixed entry path of Q34). ADR 0013 rejected a switch
    by the service manager because none is guaranteed, so the agent would
    keep its own handover for that case and have two ways to update.
    Ordinary service restarts can still happen during a job and require
    [the shipped unit](adr/0040-unit-file-keeps-runners-alive.md) to
    preserve runners.

  Whichever is chosen: systemd does start a second agent beside a running
  one. [ADR 0049](adr/0049-state-ownership.md) requires exclusive state
  ownership. How does the update transfer it and allow fallback?
  Not measured: the real handover and its fallback, a second handover in a
  row, and the launcher
  ([ADR 0006](adr/0006-windows-session-launcher-is-optional-component.md))
  on Windows. To settle together with Q34, before M8.

### Scope
- **Q19** What is explicitly out of scope (scheduling, provisioning, power
  control, result parsing, managing cached test assets)?
- **Q20** License and distribution model.

### Resolved
- **Q100** [ADR 0056](adr/0056-expected-disconnects.md) assigns planned
  disconnects to the framework. The parent coordinates device access
  and the task controller authorizes a bounded outage before it starts.
  Q60 remains open for the agent clock.
- **Q87** [ADR 0054](adr/0054-python-client.md) settles the Python
  interface, runtime support, mixed-version recovery and release artifacts
  for Q35. The [implementation plan](plan.md#supported-python-client)
  tracks delivery through an installed wheel. Q20 remains open
  for licensing and wider distribution.
- **Q67** Recovery and publication rules protect request identity
  (Q67.1–3, ADR 0027). The runner verifies its selected release (Q67.4,
  ADR 0009). Historical records and cursors exercise compatibility
  (Q67.5a–b, ADRs 0021 and 0033). Q67.5c defines the deployment gate.
  The first qualifying release is still to be recorded in M7.
- **Q98** Support direct rollback to the immediately preceding controller
  pin, including when the controller skipped published releases. Validate
  the actual pin pair in both directions before rollout
  ([ADR 0013](adr/0013-self-update.md)). Q67 covers state compatibility.
- **Q97** The controller pins the exact agent release for tests. A reverted
  pin authorizes a downgrade through the same update API. Keep the calls
  needed to identify and switch supported versions compatible. Confirm the
  pin before preparing the workspace ([ADR 0013](adr/0013-self-update.md)).
- **Q96** Report OS and execution context in `GET /v1/agent`, including
  `temp_dir` and `elevated`. Query `GET /v1/files/space` for the current
  capacity and available space reported to the agent account for a
  directory. Detailed inventory stays in the framework.
  [ADR 0050](adr/0050-target-inspection.md) records the OPS-8 decision.
  M7.23 reports startup observations when available. M7.24 queries
  filesystem space on demand.
- **Q95** Support repeated `include` and `exclude` patterns on
  `GET /v1/files/archive`. Exclusions win and unmatched selectors are
  allowed. Patterns use `/` and reject backslashes on every platform.
  The controller verifies required artifacts. [ADR 0032](adr/0032-file-access.md)
  records the FILE-4 decision. Implemented in M7.22.
- **Q94** `GET /v1/follow` with `once=true&start=end` establishes a cursor
  before a sub-case without transferring historical content. A supplied
  cursor is incompatible with `start=end`. [ADR 0033](adr/0033-following-files.md)
  records the decision for LOG-2 to LOG-4. Implemented in M7.21.
- **Q93** The test framework owns application readiness, including
  matching specific log messages. The client supplies process and stream
  operations ([ADR 0021](adr/0021-repository-layout-and-client.md)).
- **Q92** Compose occasional directory uploads in the framework using
  mkdir and individual uploads. Defer native archive ingestion and a
  supported tree upload helper ([ADR 0032](adr/0032-file-access.md)).
- **Q91** `PUT /v1/files/content` accepts `create_parents=true` to create
  missing parents in the upload request. The default requires an existing
  parent. [ADR 0032](adr/0032-file-access.md) records the decision for
  FILE-1. Implemented in M7.17.
- **Q90** Use `mkdir(clean=True)` to create or empty in place and
  `mkdir(exclusive=True)` to require a fresh final component. Both default
  to false and cannot be true together. No separate empty operation.
  [ADR 0032](adr/0032-file-access.md) records the decision for FILE-5.
  M7.18 implements `exclusive`. The [M7.19 experiment](experiments/2026-12-directory-traversal.md)
  leaves `clean` on hold pending Windows 10 mount and junction checks.
- **Q89** Support both fresh directories and clearing a provisioned
  directory while preserving its permissions (FILE-5). The controller
  owns exclusive access during preparation ([ADR 0032](adr/0032-file-access.md)).
- **Q88** A final outcome recorded during shutdown stands. Recovery
  reports interruption when the runner is gone without a final outcome.
  [ADR 0003](adr/0003-single-process-no-resume.md)
- **Q35** Ship a small Python client for the HTTP protocol. Application
  workflows stay in the controller.
  [ADR 0021](adr/0021-repository-layout-and-client.md)
- **Q86** Keep inline output on submission. Omit it on subsequent waits
  and probes to avoid reading and sending discarded prefixes during long
  commands. Verify the finished process before accepting final output.
  [ADR 0045](adr/0045-first-controller.md)
- **Q85** Follow frames carry at most 64 KiB of file data each. The
  final frame can cross the 1 MiB threshold before the group ends.
  [ADR 0033](adr/0033-following-files.md)
- **Q84** File operations use and report paths cleaned lexically on the
  target. The controller keeps the supplied spelling for resume.
  [ADR 0032](adr/0032-file-access.md)
- **Q83** A failed reply does not establish that an upload left the
  destination unchanged. Repeat only with identical content and options
  while controlling the destination.
  [ADR 0032](adr/0032-file-access.md)
- **Q82** Plain downloads read a live file. The caller supplies a stable
  source when one revision is needed across the transfer.
  [ADR 0032](adr/0032-file-access.md)
- **Q81** Use process pages for occasional read-only investigation of a
  lost submission reply. A miss leaves execution uncertain. Defer indexed
  lookup and keep scans out of automatic recovery.
  [ADR 0027](adr/0027-start-requests.md)
- **Q80** Keep whole-file verification optional and separate from delivery
  so a resumed read need only transfer the suffix.
  [ADR 0032](adr/0032-file-access.md)
- **Q79** Controllers enforce target continuity through external assignment
  or a trusted connection binding. No persistent agent ID is required.
  [ADR 0008](adr/0008-mutual-tls.md)
- **Q78** Once the controller learns the process has finished, it collects
  remaining application logs from the last committed cursor with
  `once=true`. A configurable deadline (30 seconds by default) bounds
  this step even if other writers keep producing data
  ([ADR 0045](adr/0045-first-controller.md)).
- **Q77** The Python controller starts a separate log segment on discovery,
  resume or truncation. It journals the mapping and creates a numbered
  file only when a cursor commits data for that segment
  ([ADR 0045](adr/0045-first-controller.md)).
- **Q76** Clients may request application heartbeats on captured output
  and log streams. Only data advances the output offset. Unknown events
  are skipped with their payload ([ADR 0046](adr/0046-live-stream-heartbeats.md)).
- **Q73** Each peer checks certificate validity against its own clock.
  A wrong clock can prevent reconnection until corrected.
  [ADR 0008](adr/0008-mutual-tls.md)
- **Q74** If the agent cannot load its credentials together, it refuses
  that handshake. The next handshake reads the files again.
  [ADR 0041](adr/0041-replaced-certificates-apply-to-new-connections.md)
- **Q1** Connection direction: the agent listens. [ADR 0001](adr/0001-agent-listens-for-inbound-connections.md)
- **Q2** Several clients: allowed, all with full access. [ADR 0007](adr/0007-every-authenticated-client-has-full-access.md)
- **Q3** Authentication mechanism: mutual TLS. [ADR 0008](adr/0008-mutual-tls.md)
- **Q5** Deliberate reboots follow REL-2. The agent never resumes work.
  [ADR 0003](adr/0003-single-process-no-resume.md)
- **Q6** Restart without a service: the host's startup mechanism does it.
  [ADR 0003](adr/0003-single-process-no-resume.md)
- **Q7** Evidence: best-effort capture on local disk. [ADR 0004](adr/0004-evidence-is-best-effort-on-disk.md)
- **Q8** Processes surviving an agent restart: they must (REL-4).
  [ADR 0003](adr/0003-single-process-no-resume.md)
- **Q9** Persistent volume: three separate locations. [ADR 0010](adr/0010-storage-layout.md)
- **Q10** Windows desktop session: required (PROC-7), through an optional
  launcher. [ADR 0006](adr/0006-windows-session-launcher-is-optional-component.md)
- **Q12** Interrupt and timeout: graceful stop, then forced kill of the
  tracked tree after a per-process grace period (PROC-5, PROC-6).
- **Q22** Child processes when only the agent dies: left running.
  [ADR 0003](adr/0003-single-process-no-resume.md)
- **Q23** Output capture path: straight to files. [ADR 0005](adr/0005-processes-write-output-directly-to-files.md)
- **Q26** Developer mode listens on loopback only by default (SEC-3).
  [ADR 0002](adr/0002-secure-by-default-with-developer-mode.md)
- **Q27** Exit status after an agent restart: a per-process runner records it.
  [ADR 0009](adr/0009-per-process-runner.md)
- **Q14** Retention and tailing: client-requested cleanup with an age limit
  as backstop (OPS-6); tailing handles rotation, missing files and globs
  (LOG-4).
- **Q16** Platform baseline: PLAT-1.
- **Q17** Language: Go. [ADR 0011](adr/0011-implementation-language-go.md)
- **Q28** Safe mode: networking is available; the launcher service is
  registered to start there (PLAT-3).
- **Q31** Persistent volume file system: one that both Windows and Linux can
  write (for example NTFS). State normally goes on the operating system
  volume. To retain it across reimaging, use [independent persistent
  state directories](recovery.md).
  [ADR 0010](adr/0010-storage-layout.md)
- **Q32** Protocol: versioned HTTP API. [ADR 0012](adr/0012-http-api.md)
- **Q11** Interactive input: not needed (non-goal).
- **Q13** Concurrency: a few processes at once; no resource limits (non-goal).
- **Q15** File access: FILE-2, FILE-3, FILE-4.
- **Q18** Self-update: pushed by the host, idle-only switch, automatic fallback.
  [ADR 0013](adr/0013-self-update.md)
- **Q24** Running as another user: not needed (non-goal).
- **Q25** Linux desktop session: the agent is started inside the session
  (PROC-8).
- **Q33** Recursive copy: pulling a tree to the remote system is required;
  copying within the SUT is a non-goal (FILE-3).
- **Q21** Startup notification details: CONN-3, CONN-5.
- **Q29** Certificates: renewed by replacing files; clients check the chain,
  not the host name (SEC-6, SEC-7). [ADR 0008](adr/0008-mutual-tls.md)
- **Q36** Leftover child processes: stopped by default, kept on request
  (PROC-11). [ADR 0018](adr/0018-leftover-child-processes.md)
- **Q37** Configuration: one JSON file named on the command line; developer
  mode is a command-line option (OPS-7).
  [ADR 0019](adr/0019-configuration.md)
- **Q38** The agent's own log: JSON lines in files under the state location,
  rotated by starting new files (OPS-3). [ADR 0020](adr/0020-agent-log.md)
- **Q39** Outside developer mode, starting without complete TLS credentials
  is refused (SEC-8). [ADR 0019](adr/0019-configuration.md)
- **Q40** Repository layout and module path: one module with a public client
  package. [ADR 0021](adr/0021-repository-layout-and-client.md)
- **Q41** Acceptance harness: a Go test package that starts its own agents;
  hosted CI on every change. [ADR 0022](adr/0022-acceptance-harness.md)
- **Q42** Boot identity and boot mode: the kernel session, reported from M2.
  The Windows source is Q45.
  [ADR 0023](adr/0023-boot-identity-and-boot-mode.md)
- **Q46** Third-party libraries and cgo: robust libraries are welcome, each
  one linked into the agent is listed and checked by a test, and shipped
  binaries stay free of cgo. The command line is parsed with kong.
  [ADR 0024](adr/0024-dependencies-and-cgo.md)
- **Q30** Windows graceful stop: a break event on the runner's console and a
  close message to windows, measured on a hosted Windows machine. What it
  leaves open is Q50 and Q52.
  [ADR 0014](adr/0014-stopping-a-process.md)
- **Q45** Windows boot identity: the kernel's boot time minus its bias does
  not change when the clock is set, shown by a test that sets the clock.
  [ADR 0023](adr/0023-boot-identity-and-boot-mode.md)
- **Q48** Reading file content: by the query parameter `offset`, like
  captured output, and a plain read also honors a `Range` header with one
  range, so that ordinary download tools can resume.
  [ADR 0032](adr/0032-file-access.md)
- **Q53** Polling by the runner and the agent: it stays. Log following
  brought no file notifications, because they do not carry following on
  their own on any target; the cost is a few `stat` calls a second per
  running process and per followed file.
  [ADR 0033](adr/0033-following-files.md)
- **Q56** Developer mode and a browser on the same machine: a request with
  an `Origin` header is refused and a JSON body must be declared as JSON, in
  every mode; the `Host` header must name a loopback address or `localhost`
  only in developer mode on a loopback address, because with mutual TLS the
  agent does not know its own names (SEC-9).
  [ADR 0034](adr/0034-requests-from-a-browser.md)
- **Q59** A stop request after the command has exited: it does not shorten
  the grace period of the leftover processes. They were asked to end when
  the command exited and are ended by force no later than the stop would
  end them. The process finishes as `exited` and keeps reporting the stop.
  [ADR 0031](adr/0031-stop-deadline-and-leftover-contract.md)
- **Q55** Gaps in following. A file that was emptied and written again is
  noticed by comparing the last bytes delivered with the file at every
  read, also on a resume, and is reported `truncated` or `lost`. A file
  that held a followed name only between two looks, or only while a client
  was away, cannot be noticed by the agent; a pattern that matches the
  rotated names delivers it. A rotation that copies the log and truncates
  it still delivers the content twice when a pattern matches the copy.
  [ADR 0033](adr/0033-following-files.md)
- **Q57** Replacing certificates: the agent reads the files in each
  handshake, so a replaced file applies to connections opened from then on.
  Open connections stay as they are. A client is cut off by replacing the
  client CA and restarting the agent.
  [ADR 0041](adr/0041-replaced-certificates-apply-to-new-connections.md)
- **Q58** The agent and its runners under a service manager. Under a
  systemd unit with default settings a restart of the unit, a stop, and a
  kill of the agent alone each end every runner and tracked command,
  because systemd goes by the unit's control group. The unit file that the
  project ships therefore carries `KillMode=process`; measured, runner and
  command then survive all three. Under a unit without that line they do
  not, and the agent does not warn of it. Stopping the agent's unit leaves
  tracked processes running. Q72 tracks shutdown and deployment coverage.
  [ADR 0040](adr/0040-unit-file-keeps-runners-alive.md),
  [experiment](experiments/2026-12-systemd-unit.md)
- **Q61** A request handler that encounters a full disk returns 500
  `disk_full` ([ADR 0012](adr/0012-http-api.md)). This includes a read
  that cannot create the runner lock file or record a lost runner's
  verdict. The agent keeps the request ID reserved and can settle the
  process once space returns (ADR 0029).
  A command can run without leaving a start or exit record. Tracked commands have
  no capture limit. Test authors control output volume. Only the writer
  sees a failed write, so the process record gives no truncation flag.
  [ADR 0005](adr/0005-processes-write-output-directly-to-files.md)
- **Q63** An upload to a symbolic link, and what a replaced file keeps: the
  upload replaces the link with the uploaded file, and the file that the
  link led to is not touched; a link that leads to a directory is refused.
  A replaced file keeps its owner and group as far as the agent's account
  may set them, and loses its other hard links and its extended
  attributes.
  [ADR 0032](adr/0032-file-access.md)
- **Q65** The follow cursor in a request body: not built. The cursor stays
  a query parameter. One request follows at most 256 files, a cursor for
  that many is a few kilobytes, the server accepts 1 MiB for a request line
  with its headers, and nothing sits between a controller and the agent
  that could set a lower limit. A cursor that names more files than one
  request may follow is refused with `400 invalid_cursor`.
  [ADR 0033](adr/0033-following-files.md)
- **Q68** Ordinary Stage 2 cases run in the guest from a prebuilt bundle.
  An external controller owns disruptive cases and retains their evidence
  ([ADR 0022](adr/0022-acceptance-harness.md)).
- **Q69** The order of the plan after M3: the contracts that are cheap to
  change, then mutual TLS alone, a first controller, real machines with the
  launcher, self-update, the startup notification, and release readiness.
  Each is tested by the next before more is built on it.
  [plan.md](plan.md)
- **Q64** The list of processes: answered in pages of at most `limit`
  processes, 100 unless the request says otherwise and 1000 at most,
  oldest first. `next` in an answer is the process ID to send as `after`
  for the following page. The agent looks at no more than 1,000 records
  for one request. Pages fit in 16 MiB of encoded JSON unless one process
  needs a page to itself. That page and individual process replies fit in
  50 MiB. The API shows up to 64 KiB of diagnostic text and marks any
  omitted middle. The full text stays on disk. A deferred match remains
  after the continuation so the following page can return it. A new ID
  sorts after every ID in the store, also after a restart with the clock
  set back.
  [ADR 0039](adr/0039-process-list-in-pages.md)
- **Q70** HTTP/2: the agent speaks HTTP/1.1 only, under TLS as well, so
  that developer mode and TLS speak one version.
  [ADR 0037](adr/0037-http-1-1-only.md)
