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
  Interpret `stop.forced` as recorded runner escalation and
  `leftover_children_stopped` as a best-effort count before ordinary-exit
  cleanup. Neither proves termination ([ADR 0031](adr/0031-stop-deadline-and-leftover-contract.md#published-contract-errata)).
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
  ([ADR 0018](adr/0018-leftover-child-processes.md)). On Windows with
  the default `stop` policy, the command must belong to its job from
  creation. Losing the runner must trigger termination of job members
  ([ADR 0014](adr/0014-stopping-a-process.md)).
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
supervision and evidence collection. The framework can recheck cgroup
cleanup after completion without changing the original process snapshot
or deadline decision. Report delivery failures separately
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

Question numbers stay fixed. Look under [decisions needed](#decisions-needed)
for choices and [pending qualification](#measurements-prototypes-and-qualification)
for evidence still needed. [Resolved](#resolved) records decisions.
The [roadmap](plan.md) tracks implementation and deployment checks.
The [review after M3](review-2026-12-after-m3.md) gives the evidence
behind Q56 through Q69.

### Decisions needed

- **Q4 — Privileged operations.** Which additional safeguards, if any,
  should apply even to a fully privileged agent? File access has no
  configured path list. Removal refuses filesystem roots. The planned
  in-place cleanup also refuses filesystem roots, linked roots and unsafe
  traversal ([ADR 0032](adr/0032-file-access.md)).
- **Q19 — Scope.** Which responsibilities should the [non-goals](#2-non-goals)
  explicitly exclude? Review scheduling, provisioning, power control,
  result parsing and management of cached test assets.
- **Q20 — Distribution.** Which license and distribution model should
  apply? Q87 settles the release artifacts only.
- **Q43 — Startup notification trust.** Which CA should verify the remote
  service in M9? The [provisioned credentials](adr/0008-mutual-tls.md)
  do not cover that role. A recovery environment may lack a system
  trust store (PLAT-4). [M9](plan.md#m9-startup-notification) also needs
  a way to distinguish a retried notification from another agent start.
- **Q44 — Recovery shell.** What should run Linux scripts in a recovery
  environment without `bash` (PLAT-4, M7)? See
  [script files](adr/0026-script-files.md).
- **Q49 — Interpreter selection.** Should clients choose from a fixed set
  or supply a program, arguments and script extension? PowerShell needs
  a `.ps1` file. Start requests reject `interpreter` as an unknown field
  ([ADR 0017](adr/0017-commands-as-script-or-argument-list.md)).
- **Q50 — Stopping Windows scripts.** During graceful stop the interpreter
  can continue the script after its current program exits. Is that
  acceptable, or should the runner end the interpreter first? For an
  immediate stop use zero grace. A caller can also run a program directly
  with `argv` ([ADR 0014](adr/0014-stopping-a-process.md)).
- **Q60 — Suspended time.** Should `timeout_seconds` count suspension
  and hibernation? The [deadline clock](adr/0014-stopping-a-process.md)
  may pause, depending on the OS. The framework's planned-disconnect
  allowance (Q100) leaves this question open.
- **Q62 — Privileged desktop tests.** How should a Linux desktop agent
  support privileged operations under the device's sudo policy? PROC-8
  needs the logged-in user's live session. Running the [headless
  service](adr/0048-headless-linux-service.md) under that account alone
  does not attach it to the desktop.
- **Q66 — Supervised handover.** How can an idle switch transfer
  [exclusive state ownership](adr/0049-state-ownership.md) and preserve
  [automatic fallback](adr/0013-self-update.md)? Decide with Q34 before
  M8. In the [systemd 255 experiment](experiments/2026-12-systemd-unit.md),
  a `Type=simple` stand-in lost its successor or left it unsupervised.
  With `Restart=always`, systemd could start another agent alongside it.
  Ordinary restarts during jobs must still [preserve runners](adr/0040-unit-file-keeps-runners-alive.md).
  Compare three alternatives.
  - `Type=notify` with `MAINPID=` needs systemd-specific notification
    and an intermediate process that exits. Without that step the
    successor failed to stop cleanly.
  - `Type=forking` needs a new startup mode and a PID file rewritten
    by the successor. Orderly stop was demonstrated only as root.
  - A systemd restart moves fallback into the fixed entry path. Hosts
    without a service manager would still need agent-led handover.
- **Q71 — Discovering log names.** Should the agent watch directories
  for name changes or expand patterns less often than it reads content?
  [Content polling](adr/0033-following-files.md) stays. At four scans
  per second, a macOS observation approached a third of a core for
  20,000 entries. The [hosted experiment](experiments/2026-12-perf.md)
  measured 2.8–3.3% of a core for one match among 20,000 entries.
  Measure scan cost and write and rename notification timing on Linux
  and Windows, including writes while a file remains open. The Windows
  notification delay was inferred from documentation.
- **Q103 — Stop observed during cleanup.** Should both Python examples
  retain a matching stop separately from the first finished snapshot
  even when cleanup remains uncertain? Should such a stop veto success
  in the event example? See the [stop race](experiments/2027-01-stop-exit.md)
  and the [reference admission policy](workload-reference.md).

### Measurements, prototypes and qualification

- **Q34 — Update entry path.** Prototype boot-time version selection
  through a fixed path without relying on symlinks. Check whether the
  [running executable's directory](adr/0019-configuration.md) suffices.
  Exercise real handover, fallback, consecutive switches and Windows
  port transfer under the [launcher](adr/0006-windows-session-launcher-is-optional-component.md)
  and exercise supervised handover under systemd (Q66, M8).
- **Q47 — Windows runner detachment.** Repeat [hosted Windows Server
  tests](adr/0025-detaching-the-runner.md) on Windows 10 hardware. Check
  service stop, logoff, shutdown and interactive desktop launches.
- **Q51 — Linux containment.** How will desktop and recovery launches
  provide containment? [Escaping children](experiments/2026-12-linux-process-tree.md)
  led to the [Q51.1 prototype](experiments/2026-12-linux-command-cgroups.md)
  and settled [selection and admission](adr/0051-linux-command-containment.md).
  [Runner-loss measurements](experiments/2026-12-linux-cgroup-recovery.md)
  support [recovery](adr/0052-linux-cgroup-recovery.md). Service tests
  cover both accounts (Q51.5b.3b). Controlled standalone refusal does
  not qualify individual installations (PROC-5, PROC-6, PROC-11).
- **Q52 — Windows stop and boot identity.** Extend Windows Server evidence
  to Windows 10 hardware. Check [stopping GUI programs](adr/0014-stopping-a-process.md)
  in a desktop session, job termination on runner loss and [boot time](adr/0023-boot-identity-and-boot-mode.md)
  under a standard account, hibernation and fast startup (M7, Q47).
- **Q54 — Windows log rotation.** On Windows 10, does a removed file
  retain its name until the agent closes its handle? That could delay
  recreation by up to one polling interval (250 ms). Hosted Windows
  Server results leave this open ([ADR 0033](adr/0033-following-files.md),
  M7, Q52).
- **Q72 — Service stop and shutdown.** How can operators control surviving
  work after unit stop? A [user-service trial](experiments/2027-01-user-service.md)
  distinguishes stopping one unit from losing the user manager on logout.
  Verify desktop sessions and real hardware (PROC-8, Q62).
  The [shipped system unit](adr/0048-headless-linux-service.md)
  has coverage as root and an ordinary user. In a separate [ARM64
  reboot](experiments/2026-12-ubuntu-graceful.md), the command survived
  a transient unit stop and exited with code 143 during shutdown (Q88).
- **Q75 — Short-command latency.** Every command takes one tracked path
  (PROC-2, PROC-10, PROC-12). [Wait and inline output](adr/0043-wait-and-output-on-start.md)
  are independent response options that can change on retry. Removal
  stays separate for lost-reply recovery. Repeat the [hosted measurements](experiments/2026-12-perf.md)
  on representative targets and review PERF-1 results with the owner
  ([ADR 0044](adr/0044-performance-measurements.md), M4). Hosted Windows
  had real-time scanning disabled. Reconsider the [single path](review-2026-12-simplicity.md)
  if a Windows 10 start consumes a large fraction of a second.
- **Q99 — Recovery across environments.** Only Q99.4b remains open.
  [Serving-instance binding](adr/0053-serving-instance-identity.md)
  protects new commands. Normal and rescue agents have [independent
  state](recovery.md) (Q99.4a). The [storage experiment](experiments/2026-12-recovery-roots.md)
  and [service runs](experiments/2026-12-rescue-service.md) verified
  recovery across Ubuntu guests. [Mount ordering alone](experiments/2026-12-storage-failures.md)
  could allow unintended startup. The [guard](experiments/2026-12-storage-guard.md)
  blocked four faults and recovered after restoration. The [host case](recovery-qualification.md#storage-faults)
  automates three in both environments.
  - Detached-cache automation (Q99.4b.2b.2b.2) is deferred.
  - Verify rescue availability, evidence, credentials and installation
    across reimaging (Q99.4b.3) and physical boot fallback (Q99.4b.4)
    for PLAT-4, OPS-4, SEC-5, PROC-2 and REL-4.

### Resolved

These decisions define scope and behavior. Implementation and target
qualification can still be pending. See the [roadmap](plan.md) for
delivery and [OpenAPI](../api/openapi.yaml) for shipped operations.

| ID | Decision | Reference |
| --- | --- | --- |
| **Q1** | The agent listens for inbound connections. | [ADR 0001](adr/0001-agent-listens-for-inbound-connections.md) |
| **Q2** | All authenticated clients have full access, including to each other's work. | [ADR 0007](adr/0007-every-authenticated-client-has-full-access.md) |
| **Q3** | Authenticate both peers with mutual TLS. | [ADR 0008](adr/0008-mutual-tls.md) |
| **Q5** | Deliberate reboots follow REL-2. The agent never resumes commands. | [ADR 0003](adr/0003-single-process-no-resume.md) |
| **Q6** | Without a service, the host's startup mechanism restarts the agent. | [ADR 0003](adr/0003-single-process-no-resume.md) |
| **Q7** | Capture evidence on local disk on a best-effort basis. | [ADR 0004](adr/0004-evidence-is-best-effort-on-disk.md) |
| **Q8** | Tracked commands must survive agent restart. | REL-4, [ADR 0003](adr/0003-single-process-no-resume.md) |
| **Q9** | Configure binaries, configuration and state in separate locations. | OPS-5, [ADR 0010](adr/0010-storage-layout.md) |
| **Q10** | Support elevated execution in a logged-in Windows desktop session. The optional launcher is planned in M7. | PROC-7, PRIV-1, [ADR 0006](adr/0006-windows-session-launcher-is-optional-component.md) |
| **Q11** | Exclude interactive input and remote terminals. | [Non-goals](#2-non-goals) |
| **Q12** | Interrupts and deadlines use a graceful stop followed by forced termination within the tracking boundary after the configured grace period. | PROC-5, PROC-6, [ADR 0014](adr/0014-stopping-a-process.md) |
| **Q13** | Support a few concurrent processes without per-process resource limits or priorities. | [Non-goals](#2-non-goals) |
| **Q14** | Clients request cleanup, with an age limit as backstop. Log following handles rotation, missing files and globs. | OPS-6, LOG-4 |
| **Q15** | Require resumable downloads, directory listing, recursive deletion and tree retrieval. Prefer support for a single archive. | FILE-2 to FILE-4 |
| **Q16** | Target Windows 10 x86-64 and Ubuntu 24.04 x86-64 and ARM64. | PLAT-1 |
| **Q17** | Build the agent, runner and Windows launcher in Go. | [ADR 0011](adr/0011-implementation-language-go.md) |
| **Q18** | M8 calls for host-pushed releases, idle-only switches and automatic fallback. | [ADR 0013](adr/0013-self-update.md) |
| **Q21** | M9 will report startup command results over HTTPS with the agent certificate. Trust remains open in Q43. | CONN-2, CONN-3, CONN-5 |
| **Q22** | When only the agent dies, leave runners and commands running. | [ADR 0003](adr/0003-single-process-no-resume.md) |
| **Q23** | Write captured output directly to files. | [ADR 0005](adr/0005-processes-write-output-directly-to-files.md) |
| **Q24** | Exclude running commands as another user. | [Non-goals](#2-non-goals) |
| **Q25** | Start the Linux agent inside the logged-in desktop session. Privileged access remains open in Q62. | PROC-8 |
| **Q26** | Developer mode listens on loopback by default. | SEC-3, [ADR 0002](adr/0002-secure-by-default-with-developer-mode.md) |
| **Q27** | The per-process runner records the outcome across agent restarts. | [ADR 0009](adr/0009-per-process-runner.md) |
| **Q28** | M7 requires registering the Windows launcher service for safe mode with networking. | PLAT-3, [ADR 0006](adr/0006-windows-session-launcher-is-optional-component.md) |
| **Q29** | Renew by replacing files. Clients verify the certificate chain without host name matching. See Q79 for assignment. | SEC-6, SEC-7, [ADR 0008](adr/0008-mutual-tls.md) |
| **Q30** | Windows graceful stop sends a console break and window close messages. Hosted results leave Q50 and Q52 open. | [ADR 0014](adr/0014-stopping-a-process.md) |
| **Q31** | A shared persistent volume must be writable by both operating systems. State normally lives on the OS volume. For reimaging use [independent persistent state](recovery.md). | [ADR 0010](adr/0010-storage-layout.md) |
| **Q32** | Use a versioned HTTP API. | [ADR 0012](adr/0012-http-api.md) |
| **Q33** | Support pulling a tree to the controller. Copying within the target stays outside scope. | FILE-3, [Non-goals](#2-non-goals) |
| **Q35** | Provide a small Python client for the protocol. Application workflows belong to controllers. | [ADR 0021](adr/0021-repository-layout-and-client.md) |
| **Q36** | Stop tracked leftovers by default. Allow explicit retention on ordinary exit. | PROC-11, [ADR 0018](adr/0018-leftover-child-processes.md) |
| **Q37** | Name one JSON configuration file on the command line. Select developer mode there too. | OPS-7, [ADR 0019](adr/0019-configuration.md) |
| **Q38** | Rotate the agent's JSON Lines log by starting new files in the state location. | OPS-3, [ADR 0020](adr/0020-agent-log.md) |
| **Q39** | Refuse startup outside developer mode without complete TLS credentials. | SEC-8, [ADR 0019](adr/0019-configuration.md) |
| **Q40** | Keep one Go module with a public client package. | [ADR 0021](adr/0021-repository-layout-and-client.md) |
| **Q41** | The Go acceptance suite starts its own agents. Run hosted CI on every change. | [ADR 0022](adr/0022-acceptance-harness.md) |
| **Q42** | Report boot mode and identify a boot by kernel session. See Q45 for Windows. | [ADR 0023](adr/0023-boot-identity-and-boot-mode.md) |
| **Q45** | Windows uses kernel boot time minus bias. Hosted clock-change tests verify stability. Q52 covers target checks. | [ADR 0023](adr/0023-boot-identity-and-boot-mode.md) |
| **Q46** | Use established libraries, test the linked dependency list and ship without cgo. Use Kong for command-line parsing. | [ADR 0024](adr/0024-dependencies-and-cgo.md) |
| **Q48** | Read files by `offset` like captured output. Plain file reads also accept a single HTTP range for download tools. | [ADR 0032](adr/0032-file-access.md) |
| **Q53** | Keep runner and agent polling. Filesystem notifications alone cannot provide content following on all targets. Q71 concerns names. | [ADR 0033](adr/0033-following-files.md) |
| **Q55** | Compare trailing bytes on every read and resume. Rewrites with identical trailing bytes and files present only between observations can go unseen. Matching rotated names helps, but copy-and-truncate can duplicate data. | [ADR 0033](adr/0033-following-files.md) |
| **Q56** | Reject requests with `Origin` and require declared JSON for JSON bodies. Restrict `Host` to loopback or `localhost` in loopback developer mode only. | SEC-9, [ADR 0034](adr/0034-requests-from-a-browser.md) |
| **Q57** | Load replacements on each new handshake. Existing connections persist. Replace the client CA and restart to cut clients off. | [ADR 0041](adr/0041-replaced-certificates-apply-to-new-connections.md) |
| **Q58** | The shipped unit uses `KillMode=process` so runners survive unit stop, restart and agent death. Default group termination can kill them without warning. See Q72. | [ADR 0040](adr/0040-unit-file-keeps-runners-alive.md), [experiment](experiments/2026-12-systemd-unit.md) |
| **Q59** | A stop after natural exit leaves the original leftover grace period and `exited` outcome intact. Keep reporting the stop. | [ADR 0031](adr/0031-stop-deadline-and-leftover-contract.md) |
| **Q61** | Return 500 `disk_full` even for failed lock or verdict writes during reads. Retain request IDs for later settlement. Execution can lack start or exit records. Capture is uncapped and only the writer knows of lost bytes, so there is no truncation flag. | [ADR 0012](adr/0012-http-api.md), [ADR 0029](adr/0029-runner-lock-and-control-files.md), [ADR 0005](adr/0005-processes-write-output-directly-to-files.md) |
| **Q63** | Upload replaces a symlink without changing its target. Refuse links to directories. Preserve owner and group where permitted. The replacement does not inherit other hard links or extended attributes. | [ADR 0032](adr/0032-file-access.md) |
| **Q64** | Page oldest first by increasing ID, even after clock rollback. Pass the returned `next` value as `after`, including after short pages. Respect scan and byte limits without skipping deferred matches. Keep full diagnostics on disk. | [ADR 0039](adr/0039-process-list-in-pages.md) |
| **Q65** | Keep cursors in the query. A typical 256-position cursor fits within the 1 MiB request line and header budget. Direct connections avoid smaller intermediary limits. Reject more than 256 positions with 400 `invalid_cursor`. | [ADR 0033](adr/0033-following-files.md) |
| **Q67** | Protect request identity across publication and recovery (Q67.1–3). Verify the runner release (Q67.4) and compatibility with record and cursor fixtures (Q67.5a–b). The Q67.5c [first deployment gate](state-compatibility.md) remains pending in M7. | [ADR 0027](adr/0027-start-requests.md), [ADR 0009](adr/0009-per-process-runner.md), [ADR 0021](adr/0021-repository-layout-and-client.md), [ADR 0033](adr/0033-following-files.md) |
| **Q68** | Run ordinary Stage 2 cases in the guest from a prebuilt bundle. The host controls disruptions and retains evidence. | [ADR 0022](adr/0022-acceptance-harness.md) |
| **Q69** | Sequence client contracts, TLS, controller, target and launcher checks, self-update, notification and release readiness so each stage exercises earlier assumptions. | [Plan](plan.md) |
| **Q70** | Use HTTP/1.1 only in both modes to keep transport behavior consistent. | [ADR 0037](adr/0037-http-1-1-only.md) |
| **Q73** | Each peer uses its own clock for certificate validity. Clock errors can prevent reconnection. | [ADR 0008](adr/0008-mutual-tls.md) |
| **Q74** | Fail the handshake if credential loading fails. Read the files again on the next handshake. | [ADR 0041](adr/0041-replaced-certificates-apply-to-new-connections.md) |
| **Q76** | Offer heartbeats on captured output and logs. Only payload data advances output offsets. Skip unknown events with their payload. | [ADR 0046](adr/0046-live-stream-heartbeats.md) |
| **Q77** | The example controller journals segments on discovery, resume or truncation. Create a numbered file only when a cursor commits data for the segment. | [ADR 0045](adr/0045-first-controller.md) |
| **Q78** | After completion the example drains logs from the committed cursor with `once=true`. A configurable deadline (30 seconds by default) bounds collection despite ongoing writes. | [ADR 0045](adr/0045-first-controller.md) |
| **Q79** | Controllers enforce target continuity through assignment or trusted connection binding. No persistent agent ID is required. Q99 covers serving lifetimes. | [ADR 0008](adr/0008-mutual-tls.md), [ADR 0053](adr/0053-serving-instance-identity.md) |
| **Q80** | Keep whole-file verification optional and separate so resumed reads transfer only the suffix. | [ADR 0032](adr/0032-file-access.md) |
| **Q81** | Use process pages only for occasional investigation of a lost reply. A miss leaves execution uncertain. Defer indexed lookup and exclude scans from automatic recovery. | [ADR 0027](adr/0027-start-requests.md) |
| **Q82** | Downloads read live files. The caller keeps the source stable for a consistent revision. | [ADR 0032](adr/0032-file-access.md) |
| **Q83** | A failed reply can follow publication. Retry only with identical bytes and options while controlling the destination. | [ADR 0032](adr/0032-file-access.md) |
| **Q84** | The target cleans paths lexically and reports that spelling. Controllers retain the supplied spelling for resume. | [ADR 0032](adr/0032-file-access.md) |
| **Q85** | A data frame carries at most 64 KiB. The final frame can cross the 1 MiB group threshold. | [ADR 0033](adr/0033-following-files.md) |
| **Q86** | In default mode the example requests inline output on submission and omits it from waits and recovery probes. When either confirms completion, record the outcome before fetching both prefixes by ID. Verify process and request IDs, finished state, outcome and exit code before accepting output. | [ADR 0045](adr/0045-first-controller.md) |
| **Q87** | The [installed Python wheel](plan.md#supported-python-client) implements Q35. Runtime support, version recovery and artifacts are settled. Licensing and wider distribution remain under Q20. | [ADR 0054](adr/0054-python-client.md) |
| **Q88** | Preserve final outcomes recorded during shutdown. Report interruption when the runner is gone without a final outcome. | [ADR 0003](adr/0003-single-process-no-resume.md) |
| **Q89** | Support fresh and permission-preserving workspaces. The controller owns exclusive access during preparation. In-place cleanup remains on hold. | FILE-5, [ADR 0032](adr/0032-file-access.md) |
| **Q90** | Use mutually exclusive mkdir options, both off by default. M7.18 delivers `exclusive`. M7.20 `clean` remains blocked on safe traversal and Windows 10 junction and mount checks. | [ADR 0032](adr/0032-file-access.md), [M7.19](experiments/2026-12-directory-traversal.md) |
| **Q91** | Upload requires an existing parent by default. Opt into creating parents with `create_parents=true` (M7.17). | FILE-1, [ADR 0032](adr/0032-file-access.md) |
| **Q92** | Compose occasional directory uploads in the framework. Defer native archive ingestion and a supported tree upload helper. | [ADR 0032](adr/0032-file-access.md) |
| **Q93** | The framework interprets readiness and matches log messages. The client supplies process and stream operations. | [ADR 0021](adr/0021-repository-layout-and-client.md) |
| **Q94** | Use `once=true&start=end` without a cursor to establish log positions without historical data (M7.21). | [ADR 0033](adr/0033-following-files.md) |
| **Q95** | Archive selectors allow repeated includes and excludes with slash separators. Reject backslashes. Exclusions win and unmatched patterns are valid. Verify required artifacts in the controller (M7.22). | FILE-4, [ADR 0032](adr/0032-file-access.md) |
| **Q96** | Inspect available OS and execution context at startup (M7.23) and query directory capacity and account-available bytes on demand (M7.24). Detailed inventory stays in the framework. | OPS-8, [ADR 0050](adr/0050-target-inspection.md) |
| **Q97** | Check the exact agent pin before workspace preparation. M8 must support downgrade through the same switch API and preserve identification and switching across supported versions. | [ADR 0013](adr/0013-self-update.md), [ADR 0054](adr/0054-python-client.md) |
| **Q98** | M8 must support direct rollback to the preceding controller pin even after skipped releases. Validate both directions with the actual pair before rollout. See Q67 for state compatibility. | [ADR 0013](adr/0013-self-update.md) |
| **Q100** | The framework parent coordinates device access. The task controller authorizes a bounded planned disconnect before it starts. Q60 remains open for the agent clock. | [ADR 0056](adr/0056-expected-disconnects.md) |
| **Q101.1** | The [workload reference](workload-reference.md) prepares from an external manifest pinned by the framework. The executor owns installation and installer containment. | [ADR 0057](adr/0057-workload-reference.md) |
| **Q101.2** | In the reference example each exec owns a tool tree. The trusted SDK fails the attempt on lost supervision or uncertain drain. Run cleans up the plugin tree. | [ADR 0057](adr/0057-workload-reference.md) |
| **Q101.3** | The framework submits each phase once. Require matching evidence, a clean outcome and verified drain before proceeding. Withdraw the assignment on unresolved submission or cleanup. | [ADR 0057](adr/0057-workload-reference.md) |
| **Q102** | Callers coordinate conflicting state updates. The writer isolates staging and reports publication failures. | [ADR 0058](adr/0058-state-writer-coordination.md) |
