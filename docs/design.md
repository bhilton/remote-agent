# remote-agent design

> Living document. Settled decisions link to their ADRs in `adr/`.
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
Settled so far:
- One long-running agent process, no supervisor daemon
  ([ADR 0003](adr/0003-single-process-no-resume.md)).
- Each tracked process is started by its own small runner, which waits for it,
  enforces its deadline, carries out interrupts and writes the outcome to disk
  ([ADR 0009](adr/0009-per-process-runner.md)).
- Tracked commands write stdout and stderr straight to files. Capture is
  best effort. The agent reports the size of each captured file and cannot
  tell whether the command lost output
  ([ADR 0005](adr/0005-processes-write-output-directly-to-files.md)).
- Process state lives in records on disk, not only in the agent's memory.
- Binaries, configuration and state are in three separate locations
  ([ADR 0010](adr/0010-storage-layout.md)).
- Connections use mutual TLS. Each peer checks the other chain's validity
  period against its own clock. The Go client loads credentials with
  `client.TLSConfig` ([ADR 0008](adr/0008-mutual-tls.md)).
  Both peers reject a malformed CA bundle in full. They share
  `internal/tlsfiles`, the only package outside the standard library the
  client imports ([ADR 0021](adr/0021-repository-layout-and-client.md)).
  The agent takes three PEM paths from `tls.certificate`, `tls.private_key`
  and `tls.client_ca` ([ADR 0019](adr/0019-configuration.md)).
- The agent reads its certificate files in each handshake, so a replaced
  file applies to every connection opened from then on. A load failure or
  mismatched key ends that handshake without a retry. Open connections
  stay as they are, and the agent offers no TLS session resumption. A
  client is cut off by replacing the client CA and restarting the agent
  ([ADR 0041](adr/0041-replaced-certificates-apply-to-new-connections.md)).
- A connection with no request in progress is closed after a time, and the
  headers of a request have ten seconds to arrive. Nothing else limits a
  connection: the agent does not end a transfer that stands still, and it
  does not limit how many connections are open
  ([ADR 0042](adr/0042-connections-have-an-idle-limit-only.md)).
- The protocol is a versioned HTTP API with JSON bodies. Files and logs are
  plain byte streams addressed by offset. The agent logs request failures
  classified as `disk_full` or `internal` and returns the error text to the client
  ([ADR 0012](adr/0012-http-api.md)).
- The agent speaks HTTP/1.1 only, under TLS as well, so developer mode and
  TLS speak one version and what the acceptance suite shows in one holds in
  the other ([ADR 0037](adr/0037-http-1-1-only.md)).
- On Windows, an optional launcher service starts the agent in the user's
  desktop session. The working assumption is that provisioning sets up
  automatic logon and the system service starts the agent elevated
  ([ADR 0006](adr/0006-windows-session-launcher-is-optional-component.md)).
- Settings come from one JSON file named on the command line. Developer mode
  is a command-line option ([ADR 0019](adr/0019-configuration.md)). The
  settings are explained in [configuration.md](configuration.md).
- Only one agent may serve a state location. Before opening its log or
  accessing process records it must lock `agent/agent.lock` exclusively
  or fail startup. Runners remain independent of this lock (PROC-2,
  REL-4, [ADR 0049](adr/0049-state-ownership.md)).
- The agent logs JSON lines to `agent-<sequence>.log` in the state location.
  It keeps ten files and rotates at 10 MiB
  ([ADR 0020](adr/0020-agent-log.md)).
- The agent refuses a request that a browser sends for a web page: any
  request with an `Origin` header, a JSON body that is not declared as JSON,
  and, in developer mode on a loopback address, a request addressed to
  another host name
  ([ADR 0034](adr/0034-requests-from-a-browser.md)).
- The code is one Go module with a public client package
  ([ADR 0021](adr/0021-repository-layout-and-client.md)).
- A boot is identified by its kernel session
  ([ADR 0023](adr/0023-boot-identity-and-boot-mode.md)).
- Third-party libraries are used when they are robust, and everything that
  ships is built without cgo. Dependency updates are reviewed before merge.
  CI checks the agent and client for reachable known Go vulnerabilities
  on each target. Daily scans cover all Go packages and their tests
  ([ADR 0024](adr/0024-dependencies-and-cgo.md)).
- The agent starts each runner detached: in a session of its own on Unix, and
  on Windows with a console of its own and outside the agent's job object
  where that job permits it
  ([ADR 0025](adr/0025-detaching-the-runner.md)).
- Under systemd, the unit file that the project ships carries
  `Delegate=yes` for command cgroups and `KillMode=process`, so that
  a stop or restart of the unit signals the agent only and leaves runners and their commands running
  ([ADR 0040](adr/0040-unit-file-keeps-runners-alive.md)).
  The case installs a uniquely named copy with a test-only `ExecStart`
  drop-in, adding only `User` and `Group` for the ordinary account.
  It checks the shipped start command separately
  ([ADR 0048](adr/0048-headless-linux-service.md)).
- A script file is UTF-8, with line ends for the command interpreter on
  Windows, where the runner also switches its console to UTF-8
  ([ADR 0026](adr/0026-script-files.md)).
- On Unix, a supplied `cwd` determines the initial `PWD` unless `env`
  overrides it (PROC-1, [ADR 0027](adr/0027-start-requests.md)).
- A start request is recorded before anything runs, is refused when it holds
  a field the agent does not know, and is safe to repeat with a `request_id`
  while the intended target retains the process record. A readable
  `request.json` reserves the ID across restarts even if other records
  cannot be read. In that case an identical retry returns 500 `internal`
  and different content still returns 409 `request_id_reused`
  ([ADR 0027](adr/0027-start-requests.md)).
- **Q67.2.** Publish a prepared process by renaming its sibling
  `<id>.creating` directory to `<id>`. Every stored request explicitly
  records its ID or anonymity. Retain known IDs even when other request
  fields cannot be decoded ([ADR 0027](adr/0027-start-requests.md#publishing-a-request-q672)).
- **Q67.3.** If recovery cannot account for every
  published request identity, refuse all new commands, including anonymous
  starts, with 503 `request_index_incomplete` until repair and restart.
  Report `request_index_complete` in agent information. Preserve affected
  records against deletion and expiry. Keep diagnostics,
  management of readable processes and unambiguous repeats available
  ([ADR 0027](adr/0027-start-requests.md#incomplete-request-recovery-q671)).
- **Q67.4.** Publish the selected release in `request.json` and require
  the runner to verify it before executing. Keep attribution internal
  and independent of request identity and liveness (PROC-2, REL-4, OPS-2,
  [ADR 0009](adr/0009-per-process-runner.md#runner-release-q674)).
- **Q67.5a.** Check retained process records and request fingerprints
  against real producer fixtures. Preserve field and event semantics
  across release changes (PROC-2, REL-2, REL-4, OPS-2,
  [ADR 0021](adr/0021-repository-layout-and-client.md#process-compatibility-q675a)).
- **Q67.5c.** Before the first deployment that retains state across
  versions, [qualify the release](state-compatibility.md) and freeze
  process records, stored requests and follow cursors. Keep fixtures from
  every deployed revision (PROC-2, REL-2, REL-4, LOG-2 to LOG-4, OPS-2,
  [ADR 0021](adr/0021-repository-layout-and-client.md)).
- Flush process events synchronously, including the final outcome, to
  reduce the risk of losing a result on reboot (REL-1, REL-2,
  [ADR 0004](adr/0004-evidence-is-best-effort-on-disk.md)). A readable
  outcome alone does not prove the flush succeeded. Isolate a partial
  journal write from later events so the controller can recover the
  outcome while damaged evidence still blocks Linux cgroup recovery
  actions (PROC-2, [ADR 0052](adr/0052-linux-cgroup-recovery.md)).
- Captured output is read and followed by byte offset. The agent wakes
  waiting requests when a runner it started ends
  ([ADR 0028](adr/0028-output-by-offset.md)).
- Clients choose a quiet interval per request for live output and log
  following (LOG-1 to LOG-3, PROC-4). The agent sends framed output when
  heartbeats are requested and repeats the cursor for quiet logs. Clients
  allow for scheduling delays when choosing their own read timeouts
  ([ADR 0046](adr/0046-live-stream-heartbeats.md)).
- **Q51.3b** ([ADR 0051](adr/0051-linux-command-containment.md)).
  On Linux, `processes.containment` defaults to `cgroup` in normal mode
  and `process_group` with `--dev`. Explicit configuration wins. Warn
  when using process groups. Never downgrade on failure. Keep job objects
  on Windows and process groups on macOS ([ADR 0014](adr/0014-stopping-a-process.md)).
  Check cgroup readiness with a bounded helper in a private group.
  After forced exit, verify drain within the same probe deadline.
  Report `process_containment` and `process_containment_available` at
  `GET /v1/agent`. A failed startup check blocks new execution with
  503 `containment_unavailable` until repair and restart. Preserve
  diagnostics, process management, retained retries and the precedence
  of incomplete request recovery. After acceptance, a placement failure
  known to precede execution yields `start_failed` and retains the ID.
- **Q51.4a** [Linux cgroup recovery](adr/0052-linux-cgroup-recovery.md)
  requires independent ownership evidence before execution. Preserve
  children only on recorded ordinary exit with `keep`. Reconcile abandoned
  groups even with expiry disabled. Report cleanup separately from the
  process outcome. Protect unresolved history, refuse new execution and
  block release switches while abandoned work might remain. Preserve
  diagnostics, replay and management. Clear the refusal automatically
  once safe. Released children and empty directories awaiting removal
  do not prevent a switch.
- **Q51.4b** The runner publishes independent ownership and marks the
  process before cgroup execution. The agent commits release under the
  runner lock and collects verified empty groups, even with age expiry
  disabled. Deletion returns 409 `cleanup_unconfirmed` while ownership
  is unresolved (PROC-11, REL-4, OPS-6, ADR 0052).
- **Q51.4c** Recover verified abandoned Linux groups after runner loss,
  including inherited runners without a client read. Preserve outcomes
  and uncertain evidence. Resume graceful termination and forced retries
  across agent restarts using durable progress in the ownership record
  (PROC-2, PROC-5, PROC-6, PROC-9, PROC-11, REL-4, OPS-6, ADR 0052).
- **Q51.4d.1** Report `cleanup` separately on finished processes with
  Linux cgroup ownership. Retain confirmed drain or intentional release
  with process history. An unconfirmed disposition may resolve after
  the outcome. Waiting for an outcome never waits for cleanup (PROC-2,
  PROC-9, PROC-11, REL-4, OPS-6, ADR 0052).
- **Q51.4d.2** Report `process_cleanup_ready` on each agent query and
  recheck before accepting new work. Refuse new execution with 503
  `cleanup_unconfirmed` while abandoned Linux cgroup work might remain.
  Briefly recheck disappearing events files during concurrent removal.
  Require verified absence or fresh evidence that permits admission.
  Allow concurrent healthy commands, retained repeats and management
  (PROC-2, PROC-9, PROC-11, REL-4, OPS-2, OPS-6, OPS-8, ADR 0052).
- **Q51.5a** Require delegated probe, ownership, runner and portable
  cgroup cases in both Ubuntu CI jobs under an ordinary account and
  root. Verify execution and teardown for each account (QA-1, PLAT-1,
  PRIV-1, PROC-5, PROC-6, PROC-11, REL-4, ADRs 0051 and 0052).
- **Q51.5b.1** Verify graceful, forced and zero-grace stops, deadlines,
  default cleanup and intentional retention with children in the original
  process group, a new group and a new session. Exercise escalation when
  only one child ignores SIGTERM (PROC-5, PROC-6, PROC-11, ADR 0051).
- **Q51.5b.2a** Exercise all three arrangements through the controller.
  Verify stop, deadline, default cleanup, retention and runner loss
  while unrelated work survives. Replay a live request across agent
  restart and check cleanup separately from the command outcome
  (PROC-2, PROC-5, PROC-6, PROC-9, PROC-11, REL-4, OPS-8, ADRs 0051 and 0052).
- **Q51.5b.2b** Require standalone checks under an ordinary account
  denied cgroup creation on both Ubuntu architectures. Verify refusal
  of new work, continued management and explicit process group selection
  (OPS-1, OPS-7, OPS-8, PRIV-1, PROC-2, PROC-5, REL-4, ADR 0051).
- **Q51.5b.3a** Verify that a tracked command survives restart, deliberate
  stop and start, and automatic crash recovery under the shipped root
  service and the documented ordinary-account override
  (REL-4, PRIV-1, OPS-1, PROC-2, ADRs 0040 and 0048).
- **Q51.5b.3b** Verify surviving descendants across process groups and
  sessions, request replay, admission alongside inherited work, independent
  stops and confirmed cleanup under both service accounts (PROC-2, PROC-3,
  PROC-5, REL-4, PRIV-1, OPS-8, ADRs 0048, 0051 and 0052).
- **Q99.1** Report a fresh `instance_id` for each serving lifetime through
  `GET /v1/agent`. The ID stays fixed across credential renewal and
  reconnects (OPS-8, [ADR 0053](adr/0053-serving-instance-identity.md)).
- **Q99.2a** Bind every new command to the serving instance inspected
  by the controller. Preserve the ID across retries. Recover retained
  requests before checking the instance for new work
  (OPS-8, PROC-2, REL-4, [ADR 0053](adr/0053-serving-instance-identity.md)).
- **Q99.2b** Exercise both an accepted request and one that never reached
  the agent at the same HTTPS address across restarts, configured recovery,
  independent state and credential changes. Count executions outside both
  state directories because neither agent can report the other's history
  when state is separate (PROC-2, REL-4, SEC-5, SEC-6, PLAT-4, OPS-8,
  [ADR 0053](adr/0053-serving-instance-identity.md)).
- **Q99.4a** Give normal and recovery agents independent persistent
  state directories. Each checks its own request index. After exclusive
  handoff, collect accessible logs and output through the file API.
  Reconcile outcomes through the original process API. Keep unresolved
  work uncertain and authorize rescue commands separately
  ([recovery procedure](recovery.md), PROC-2, REL-4, PLAT-4, OPS-4, SEC-5,
  [ADR 0053](adr/0053-serving-instance-identity.md)).
- A runner holds a lock for as long as it lives. The agent tells a living
  runner from a lost one by that lock, and gives every process without a
  runner its outcome. The agent asks a runner to act by writing a file
  ([ADR 0029](adr/0029-runner-lock-and-control-files.md)).
  [Restart tests](experiments/2026-12-runner-exit.md) verify lock
  release before starting a replacement that must report runner loss.
- A finished process is removed on request, and by an age limit of 30 days
  as the backstop ([ADR 0030](adr/0030-removing-processes.md)).
- A start request sets the deadline, the grace period and what happens to
  leftover processes; a stop request has no parameters
  ([ADR 0031](adr/0031-stop-deadline-and-leftover-contract.md)).
- Files are named by absolute paths. Removal refuses filesystem roots.
  The Q90 cleanup contract also refuses linked roots and unsafe traversal.
  Content is read by offset like captured output, and also by a `Range`
  header. An upload uses a short temporary name in the destination
  directory that avoids the requested name or a dangling link’s missing
  target. A single rename publishes the file. A directory is delivered
  as one tar stream. The controller owns exclusive access to the
  workspace during preparation. The agent keeps no persistent workspace
  locks or leases
  ([ADR 0032](adr/0032-file-access.md)).
- Several files are followed in one request by looking at them at a fixed
  interval, without operating system file notifications. A file is known by
  its identity on disk, and the cursor that the client holds carries all the
  state. Resume checks up to 256 bytes immediately before the cursor
  position. Version 1 cursors survive idle upgrades and rollbacks on
  the same machine. Additional fields must be safe to ignore and to lose
  when an older agent issues a fresh cursor. If a known identity cannot
  be opened or verified on resume, its pending position counts toward
  the 256-file limit and travels with each cursor. Continuous following
  retries pending positions at the polling interval. A read failure on
  an open file is reported once and retried on the next pass unless the
  file is ending after rotation or removal
  ([ADR 0033](adr/0033-following-files.md)).
  Ordering is per file. One-shot collection uses slots freed by draining
  before committing the cursor, with at most one extra delivery pass for
  capacity. Report skipped identities still unaccounted for at that cursor.

[Command supervision and recovery](architecture.md) explains how the
agent implements these decisions. The [HTTP integration guide](api.md)
shows how to run a command, recover a lost reply and resume streams.
[OpenAPI](../api/openapi.yaml) defines the shipped contract.

Provisioning and orchestration assign the target. Controllers must ensure
the same target handles retries and resumes, stopping if the assignment
is uncertain. CA trust alone allows another agent to answer (ADR 0008).

The [first controller](adr/0045-first-controller.md) exercises tracked
commands over mutual TLS from Python independently of the Go client
(SEC-1, SEC-5, SEC-7, PROC-1, PROC-2, PROC-3, PROC-9, PROC-12).
Live mode follows captured bytes by offset and application logs by
committed cursor (PROC-4, LOG-1 to LOG-4). A follow group carries less
than 1 MiB plus 64 KiB of file data, excluding JSON lines (ADR 0033).
The controller reports collection failures separately from the remote outcome.

Standalone transfers stream one regular file at a time (FILE-1, FILE-2).
Uploads verify SHA-256. The caller reserves the destination because
an upload error can follow a successful replacement (ADR 0032).
File metadata reports paths cleaned using the target's rules (ADR 0032).
A plain read fixes the byte range at open.
Callers keep the source stable for a consistent download (ADR 0032).
Downloads resume by offset with saved source metadata and optional
SHA-256 verification (ADR 0045). A separate checksum
reads the entire source without progress messages. If unavailable, the
controller retains the download for explicit verification on resume.

Both command modes recover across agent restarts (REL-4). Retry a
transiently failed submission with the same request ID and expected
instance within a finite budget. Report recovery only after validating
the returned request ID, process ID and state. If a retry is refused,
warn that an earlier attempt may have executed (Q99.3, ADR 0045).
Once identified, recover the process by ID and captured output by offset.
Keep previously saved output on invalid framing. A well-framed but shorter
snapshot can supply partial evidence and cannot establish completeness.
In default mode, omit output on subsequent waits and retrieve
both prefixes after recording completion. If the combined lookup returns
HTTP 500 with code `internal`, verify the finished process again before
reading the streams separately (Q86, ADR 0045). Report both streams’
completeness with the known outcome.
An interrupted outcome is final (REL-2, ADR 0029).
The example consumes the published HTTP contract. Record any gap under Open
questions before building on the affected operation.

### Supported Python client

The [Python client](../python/README.md) supports typed, synchronous
inspection over mutual TLS, explicit version checks and structured
errors. Identification requires version, OS and architecture. Missing
readiness observations remain unknown. The client streams live output
and follows logs with byte offsets and opaque cursors ([ADR 0054](adr/0054-python-client.md)).
Threads may share a client within a worker process. Inspection and stop
remain available during waits and open streams. Losing a worker leaves
its remote commands tracked and sibling clients able to continue their
own work and manage those commands (CONN-4). The caller
controls connection reuse, timeouts and retries. An explicit replay
keeps the immutable request and its inspected instance ID.
The client distinguishes transient communication failures from malformed
replies and HTTP errors, even when an error body is interrupted. The
caller decides whether replay is safe (PROC-2, REL-4, ADR 0054).

The client submits commands, looks them up and waits once per call,
optionally returning captured bytes (PROC-2, PROC-9, PROC-12). A wait
may return an unfinished process. Applications manage local subprocess
timeouts. A controller can independently bound the workload on its own
clock, request a stop of the tracked process and escalate externally
if necessary (PROC-5, PROC-6). It may observe structured events in
append-only files asynchronously (LOG-2, LOG-3). Event delivery can
lag execution, so operation watchdogs based on it are best effort.
Applications can proceed without controller approval of each subprocess.

For planned loss of connectivity, the framework coordinates active tasks
and reserves the device against new work. The task controller registers
a bounded allowance before acknowledging the transition through a file.
Keep the task deadline active and verify recovery according to the
requested transition. Restoring ordinary monitoring does not by itself
permit new work. Verify recovery for the reserved attempt and transition
independently of the task verdict (Q100, FILE-1, LOG-2, REL-4, ADR 0056).

List one page per call, continuing from the returned position even
when filters leave a page empty. A stop request returns a snapshot.
Observe the final outcome separately before explicitly removing a
record and its captured output (PROC-2, PROC-5, OPS-6, ADR 0054).

Decode captured stdout and stderr independently (PROC-2, PROC-3, PROC-12).
Report missing or malformed file observations as `InvalidOutput` with
any valid size. Preserve the verified process and healthy sibling stream.
Capture mode contradictions remain protocol errors (ADR 0054).

Read a finite snapshot of either captured stream from a byte offset
with bounded memory (PROC-3, PROC-12). Validate raw framing before
delivering bytes and expose the absolute end offset. The controller
can then distinguish how much output it observed from how much it
saved before a disconnect. Recovery is explicit.

Follow captured stdout and stderr as separate streams of complete binary
data and heartbeat events (PROC-4, LOG-1, LOG-3, ADRs 0046 and 0054).
Resume from the bytes retained. A controller may interrupt a blocked
reader independently of the remote command and other client operations.

Record log positions before work with `Client.logs.baseline`. Reject
incomplete baselines. Collect application logs with `Client.logs.collect`
in complete cursor groups, including file changes and errors. Save each
cursor with the evidence retained and resume explicitly. Only normal
exhaustion confirms the drain finished (LOG-2 to LOG-4, ADRs 0033 and 0054).

Use `Client.logs.follow` for continuous observation, including files that
appear after the request opens. Receive complete cursor batches even
when quiet. Observation runs independently of command control. Cancel
and settle pending evidence writes before draining bytes from the last
saved cursor (LOG-2 to LOG-4, CONN-4, ADRs 0033, 0046 and 0054).

The example controller reads typed output events and log batches through
the installed client. Only its coordinator writes evidence and advances
resume positions. Discard messages from replaced readers so a blocked
request cannot delay the final drain or write late evidence (PROC-4,
LOG-1 to LOG-4, ADRs 0045 and 0054).

The [workload example](workload-events.md) checks that an independent
executor and framework agree on event order, outcomes and artifacts.
Keep workload semantics in the example. Verify local evidence before
testing remote delivery. Use the installed wheel to deploy the executor
after checking the agent version, supervise execution on the controller clock and
reconcile process outcome independently of collected evidence (QA-1,
SEC-5, PROC-2, PROC-5, PROC-6, FILE-1, FILE-5, LOG-2 to LOG-4, ADR 0055).

The workload collector follows a single append-only event file and
drains it from the last saved batch. Validate each completed record
against the workload lifecycle before reporting it. Preserve partial
records across reconnects and distinguish live delivery from final
collection. Optional framework callbacks run in sequence independently
of process supervision and evidence collection. Report delivery failures
separately and finish all callback work before returning. A live event
alone cannot authorize a control write (LOG-2 to LOG-4, FILE-1, CONN-4,
QA-1, ADRs 0055 and 0056).

Qualify live recovery separately for a lost connection and replacement
of the serving agent. Keep the controller running. Verify progress
during agent downtime and delivery after reconnection while the same
command is still running (LOG-3, REL-4, PROC-2, QA-1).

Qualify failure reporting through the installed client. Verify that the
executor can time out with no controller connected and that the controller
can stop a live attempt on its own deadline. Preserve the process exit
code independently of the verdict. Incomplete evidence cannot establish
success or erase an explicit operation failure (PROC-2, PROC-5, PROC-6,
QA-1, ADR 0055).

Use the installed client for standalone transfers (FILE-1, FILE-2,
ADRs 0045 and 0054). Keep recovery and local publication in the
controller. Allow a request-specific read timeout for `files.checksum`
because hashing can take longer than an ordinary read without sending
any data. Concurrent requests keep their own timeouts.

Use `Client.files.write` for one verified upload of bytes or a known
length from a binary reader (FILE-1, FILE-2, ADR 0054). Check the size
and SHA-256 in the reply against the bytes sent. The caller controls
the destination and any retry because publication can precede failure.

Use `Client.files.archive` to stream selected directory contents as raw
tar bytes (FILE-4, ADRs 0032 and 0054). Keep the source stable, consume
the response to completion and verify required members. Restart an
interrupted collection from the beginning.

Use `Client.files.read` to stream a finite range from an explicit byte
offset through the same `ReadStream` as captured output (FILE-1, FILE-2,
ADR 0054). Check the absolute end before appending to a partial download.
The caller keeps the source stable and resumes from bytes retained.

Use `Client.files` to inspect a target path, query directory space and
compute a file checksum (FILE-1, OPS-8, ADR 0054). The target interprets
path strings. Keep the agent's returned spelling and timestamp precision
in immutable results. Create directories with optional exclusive
creation, list entries with per-directory traversal errors, and remove
paths with explicit recursion and missing-path handling (FILE-1, FILE-3,
FILE-5, ADR 0054). A broken listing yields no result.

The framework checks the exact agent pin before preparing a workspace.
Inspection, operational diagnostics and the M8 release switch must work
across supported pin pairs. The controller deployment includes the
matching wheel and separate binaries for all target platforms.
[Release assembly](release.md) checks the version, clean source revision,
target coverage and file digests together (OPS-2, QA-1, ADR 0054).
Qualify a private copy against an independently supplied checksum digest
and pin. Check the installed package before starting work, the serving
version and platform on every start and the results of the required
integration cases (QA-1, OPS-2, ADR 0054).
Hosted CI qualifies one assembly across the development test matrix.
Each job verifies the expected native target and the Python minor version
inside the installed wheel environment (QA-1, OPS-2, ADR 0054).
For each push to main, derive one version from the tested commit.
After `check` succeeds, publish the six qualified files under an
immutable tag at that commit (OPS-2, QA-1, ADR 0054). Publication
alone does not qualify a pin for deployment with retained state.
Rehearse a [clean installation](installation.md) from published files
on a disposable host without a checkout. Use temporary evaluation
credentials, verify the serving instance and readiness, then demonstrate
command output and recovery of a retained submission after a lost reply
(OPS-1, OPS-2, OPS-8, PROC-2, SEC-4, SEC-5, SEC-7, SEC-8, QA-1, ADR 0054).

Repeat the installation manually on hosted Linux x86-64, Linux ARM64
and Windows x86-64 runners. Record the selected release and the source
revision of the examples separately. Verify both directions of mutual
TLS, the launched identity and platform-specific teardown (PLAT-1,
SEC-5, SEC-7, OPS-1, OPS-8, QA-1, ADR 0054).

The [example controller](../examples/controller/README.md) uses the
client's inspection, command operations, finite output
and HTTPS setup. Its CLI requires
a serving instance ID and reports the complete inspection document from
the same request. The example owns its recovery budgets, verification
policy and evidence storage.

## 5. Testing strategy
The acceptance suite is written in Go and tests the agent only through its
public contract: the
API, the startup notification and the files it promises to leave on disk
([ADR 0015](adr/0015-acceptance-testing.md)).

**Stage 1: single host.** One command, `go test ./acceptance/...`, builds the
agent, starts it on the same machine with a temporary state location, and runs
the suite against it ([ADR 0022](adr/0022-acceptance-harness.md)). It runs
natively on each operating system, on a developer machine and in hosted CI:
on Linux and Windows for every change. On macOS it runs on the developer's
machine, and hosted CI builds and vets that target.

On Linux and macOS, run `make check` during development and `make all`
to include race detection and installed-wheel integration. Both accept
uncommitted changes. Release assembly tests run separately from a clean
checkout (QA-1, PLAT-2, [ADR 0022](adr/0022-acceptance-harness.md)).

The CI job `check` requires all development, assembly, qualification
and shipped-code vulnerability checks to succeed (QA-1, OPS-2,
[ADR 0022](adr/0022-acceptance-harness.md)). Queue pushes to main so
a newer commit cannot displace a waiting release candidate.

Run representative cases in both developer mode and mutual TLS when
the transport can affect the result. Exercise additional variants of
the same exchange once, and keep cases that require a particular mode
in that mode ([ADR 0022](adr/0022-acceptance-harness.md)).

For restarts in the single-host suite, check that the listen record
changed and belongs to the launched process. Verify its start time
against the API. A PID can be reused ([ADR 0022](adr/0022-acceptance-harness.md)).

Stage 1 covers the following contracts.
- process start, tracking, capture, deadlines and stopping;
- following logs, including rotation, late-appearing files and globs;
- file operations, including resumed downloads;
- killing and restarting the agent while a process runs (REL-4);
- reboot handling, by restarting the agent with a different boot identity
  (a setting available only in developer mode);
- mutual TLS, with separate throwaway agent and client CAs;
- self-update and fallback, using two test builds, one of them broken on
  purpose;
- the startup notification, received by a small listener inside the suite.

**Stage 2: virtual machines.** Ordinary cases run inside the guest,
including cases that restart only the agent. A per-target bundle supplies
the suite, agent, helper and matching contract documents from one
revision so the guest needs no development toolchain. The builder checks
imports and dependencies in a clean checkout. The compiled suite checks
the unpacked files beside it before running ordinary cases. Python and
performance exercises run separately. An external controller
owns cases that can stop or suspend the test process. It keeps evidence
outside the guest and determines the result
([ADR 0022](adr/0022-acceptance-harness.md)). Stage 2 adds real reboots,
hard hangs, hibernation, Windows safe mode and the Windows launcher
with a desktop session.

Linux bundles also carry the shipped systemd unit from the same revision.
The guest runs the same root and ordinary-account REL-4 cases as CI when
`REMOTE_AGENT_SYSTEMD=1` is set. Ordinary runs skip this privileged case
([ADR 0048](adr/0048-headless-linux-service.md)).

The separate Ubuntu service boot case checks REL-3 and OPS-1 with the
shipped unit enabled. After an orderly reboot the external controller
observes automatic startup without launching an agent. It verifies the
owner of the state lock, a completed command and its output, a safe repeat
with one execution and new work (PROC-2, REL-2,
[ADR 0048](adr/0048-headless-linux-service.md)). The controller retains
evidence outside the guest.

Only a confirmed event and observed compliance pass a disruptive case.
A confirmed event and observed contract violation fail it. Report a known
environment problem that prevents evaluation as an infrastructure error.
If the evidence is insufficient, report the case as inconclusive.
Loss of contact alone cannot establish the event. Save the starting
state off the guest before disruption and record observations as they
arrive. Each case defines its event evidence and any extra diagnostics.

The guest non-return case (QA-1, PLAT-1) checks whether the external
controller retains evidence and ends its recovery attempts within budget
after one opt-in forced stop of the assigned disposable Ubuntu VM.
The host leaves the guest offline and repeatedly checks for Lima's
`Stopped` state through the recovery deadline. Require at least two
confirmations and a fresh confirmation after any temporary observation
failure. The [Ubuntu experiment](experiments/2026-12-ubuntu-nonreturn.md)
uses `-recovery-timeout=30s` for the
stop and all observations together.
A passing controller result leaves the process outcome unverified and
REL-2 inconclusive. Finalize the verdict and close the journal before
restoring the guest and cleaning up the run. Report restoration separately
([ADR 0022](adr/0022-acceptance-harness.md)).

Stage 2 bounds infrastructure waits and lets them vary with the target.
Pace retries within a configurable recovery budget. Preserve the timing
of the contract under test and the Stage 1 defaults.
Both stages accept the same optional duration flags for agent startup,
shutdown, requests, process observation and helper synchronization
([ADR 0022](adr/0022-acceptance-harness.md)). Nested waits share the
remaining time so retries cannot extend the operation. Leave time for
cleanup and report bounded evidence when an observation expires.

The host-side Go reboot case checks REL-2 and boot identity from one
independently confirmed full reboot. It requires continuity of the
assignment, appends JSON Lines evidence outside the guest and uses a
single recovery deadline from the disruption request onward
(`-recovery-timeout`, default 5m, with a 10s default per API request).
Scripted HTTPS and environmental observations test the controller's
decisions independently of real VM runs
([ADR 0047](adr/0047-disruptive-reboot-controller.md)).

The [Ubuntu reboot experiment](experiments/2026-12-ubuntu-reboot.md)
checks the environmental prerequisites separately. The host verifies
the guest assignment, probes a controlled workload and observes a kernel
change independently of the agent. A successful experiment leaves the
agent outcome and HTTPS assignment checks for the disruptive case.

The [host rehearsal](adr/0047-disruptive-reboot-controller.md) exercises
the controller through workload preparation on an assigned Ubuntu guest.
Each HTTPS connection verifies the provisioned agent certificate as well
as its chain. After an independent liveness check, the controller releases
the workload and verifies normal completion. This case tests assignment
and submission without interrupting the guest.

The separate opt-in Ubuntu case checks REL-2 across one forced guest
restart. It syncs provisioning before launch and leaves process durability
to the agent. The host confirms the original assignment, persistent run
marker and changed kernel session before starting one recovery agent on
the original state. It checks the original process and boot identities
over a new pinned connection ([ADR 0047](adr/0047-disruptive-reboot-controller.md)).

The opt-in [two-guest qualification](adr/0047-disruptive-reboot-controller.md)
checks unattended [service startup](adr/0048-headless-linux-service.md),
persistent cache identity, exclusive handoff, evidence retrieval and
repair across normal and rescue boots (Q99.4b.2a, PLAT-4, OPS-4, OPS-5,
REL-3, REL-4, PROC-2, SEC-5, QA-1). It does not reimage either guest.

Simulated reboot cases verify that the API preserves recorded outcomes
and reports interruption for unfinished work without a runner (Q88).
The forced restart case requires interruption. The Ubuntu orderly reboot
case also accepts `exited` with code 143 or 137 for its gated helper.
This test expectation imposes no restriction on the exit codes the agent
preserves for other workloads.

The Ubuntu orderly reboot measurement (Q72, REL-2, QA-1, PLAT-1)
uses the same external controller and a single guest `systemctl reboot`
request over SSH. Require persistent journaling before disruption. Verify
that PID 1 stopped `multi-user.target` after the final workload probe in
the original boot, separately from confirming the new kernel session.
Report measurement completeness separately from the process, reason and
boot identity findings. A complete measurement that reveals a REL-2
violation fails the Go test ([ADR 0047](adr/0047-disruptive-reboot-controller.md)).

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
