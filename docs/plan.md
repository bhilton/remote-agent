# Build plan

**Built** — The agent and typed Python client ship together as three
target binaries and one wheel. The [release pipeline](#release-qualification)
qualifies and publishes them from the same revision.

**Next** — Exercise [command continuity beyond 24 hours](#remaining-machine-and-launcher-work)
on a disposable target. Repeat the [M4 measurements](#m4-performance)
when representative Ubuntu and Windows 10 systems are available.

**On hold** — M7.20 and the [in-place variant of M7.25](#verify-the-combined-workflow)
need safe traversal and Windows 10 evidence.

**Before deployment** — Check target assignment before shared use and
complete the [compatibility gate](#deployment-checks) before retaining state
across releases.

## Milestone overview

| Milestone | Delivered | Outstanding |
| --- | --- | --- |
| M0–M3 | [Agent, Go client and acceptance suite](#agent-and-controller) | Target qualification under M7 |
| [M4](#m4-performance) | Bounded process replies, disk errors and inline output | Representative measurements and targets |
| M5–M6 | [Mutual TLS and example controller](#agent-and-controller) | None |
| [M7](#m7-real-machines-and-the-launcher) | Portable tests, Linux service, [Python wheel](#supported-python-client) and recovery checks | Target validation, cleanup, launchers and deployment checks |
| [M8](#m8-self-update) | Handover experiments | Self-update and rollback |
| [M9](#m9-startup-notification) | Controllers query the agent after restart | Startup command and notification |
| [M10](#m10-release-readiness) | Packaging, publication, installation checks and [developer commands](#developer-commands) | OpenAPI publication, CLI, macOS limitations and license |

Use [requirements](design.md) and accepted decisions for scope. Record
API gaps as open questions before building on them. Update OpenAPI alongside
implementation. Close each milestone with [single-host acceptance](adr/0015-acceptance-testing.md)
on Linux and Windows. Update the relevant milestone when work lands and
advance **Next**. Keep measurements with their [experiments](experiments/).

## Remaining work

### Qualification priorities

**Assessment after #257.** These are recommendations for selecting
work alongside PROC-4. Keep the existing holds and deployment gates.

1. **Run two programs through one event controller** (PROC-3, PROC-5,
   PROC-6, LOG-2). The [remaining integration check](framework-gaps.md#one-controller-for-two-programs)
   tests whether a new workload can preserve a failure and publish useful
   progress without adding controller logic. It needs no special hardware.
2. **Test container delegation on a disposable Linux host** (Q51,
   PROC-5, PROC-6, PROC-11). The [ordinary pods](experiments/2026-12-workload-supervision.md#container-admission)
   could not start with cgroups. The [real executor](experiments/2027-01-recoverable-timeout.md)
   drained timed-out tools under systemd delegation. The missing evidence
   is whether a container runtime can provide that boundary privately.
   Start with the [two-container trial](framework-gaps.md#qualify-deployment-boundaries).
   Stop if it requires unrestricted access to the host hierarchy.
   Record any configuration that cannot support nested cleanup.
3. **Prioritize Windows 10 x86-64 when a target is available** (Q47,
   Q52, Q54, Q68, Q90). One provisioned machine can cover the ordinary
   [portable suite](../acceptance/bundle/README.md), open-handle rotation
   and [junction identification](experiments/2026-12-directory-traversal.md#windows-10-checks).
   Run non-destructive identification before considering in-place cleanup.
   Schedule logoff, power transitions and GUI stops separately. Use a
   representative machine with normal scanning for [M4](#m4-performance).
4. **Before shared use, exercise assignment end to end** (Q79, SEC-5).
   The [transition matrix](experiments/2026-12-command-transition-ci.md)
   already covers command replay and live renewal. With the deployment's
   actual routing or credential policy, lose a reply and change the target
   behind the address. Require no work or upload on the replacement and
   no mixing of resumed bytes. Check authorized renewal as a positive
   control. [Serving identity alone](adr/0008-mutual-tls.md#keeping-the-same-target-across-requests-q79)
   cannot protect file operations or the initial inspection.

For recovery deployments, first prove that rescue can modify the
[actual next boot disk](experiments/2026-12-recovery-roots.md#recommendation-and-limits) on a
separate disposable fixture (Q99.4b.3). A copy that never boots cannot
qualify reimaging. Leave physical fallback to Q99.4b.4.

Avoid another generic latency or timeout comparison without a new
failure or representative workload. The [controller measurements](experiments/2027-01-controller-waits.md)
support the current API. Keep M8 behind launcher qualification and
start the [retained-state checklist](state-compatibility.md) when the
first deployment pin is selected.

### Workload reference

The [integration guide](framework-integration.md) connects the framework
trials to the shipped client. The [diagnostic trial](experiments/2027-01-recoverable-timeout.md)
shows how a plugin can continue after verified cleanup and retain a tool
timeout as a failure. The [controller comparison](experiments/2027-01-controller-waits.md)
measures waits, live follow, inline output and recovery scans under added
latency. The [gap analysis](framework-gaps.md) covers remaining hardware
and deployment checks.

The [reference example](../examples/workload/reference/README.md) is built
from source. See the [acceptance criteria](workload-reference.md)
and [framework trials](experiments/2026-12-workload-framework.md).
The [matched cleanup experiment](experiments/2027-01-matched-phase.md)
compares phase-scoped helpers under a script and a standalone executor.
The [Windows follow-up](experiments/2027-01-atomic-windows-job.md) tests
job assignment at creation and command lookup compatibility.
The [read-only recovery trial](experiments/2027-01-read-only-recovery.md)
measures how a replacement worker finds a command after a lost reply.
The [stalled evidence trial](experiments/2027-01-stalled-evidence.md)
checks completion and deadline stops while a callback and a log reader hang.
The [recovery trial](experiments/2027-01-evidence-recovery.md) compares
live gaps with final reads after a disconnect, rotation and file overflow.
The [stop race](experiments/2027-01-stop-exit.md) compares zero exit,
deadline expiry and late stop observations. Both Python examples report
[observed stops](adr/0055-workload-example.md#stops-during-cleanup-q103)
separately from cleanup (Q103).
The [quiet command trial](experiments/2027-01-quiet-clock.md) separates
tool and runner timeouts from wait expiry and transport inactivity.
Retries preserved the original controller deadline across target timer rates.
The [background monitor trial](experiments/2027-01-background-monitor.md)
checks final CSV rows after a foreground script fails and the controller
stops only the monitor on Linux and Windows.
The [background server trial](experiments/2027-01-background-server.md)
checks application readiness and shows how the parent locates and stops
a server after losing its client worker.

- [x] **Q101.1** Prepare from a pinned external manifest. Verify offline
  imports and withhold readiness on failed installation or uncertain drain.
- [x] **Q101.2** Exercise the SDK with concurrent tools, verified cleanup
  and owner loss on Linux and Windows.
- [x] **Q101.3** Qualify standalone and agent-managed execution, including
  ambiguous submissions and outer cleanup (PROC-2, PROC-5, PROC-6,
  PROC-11, LOG-2, FILE-1, QA-1).

### M4. Performance

Use the [hosted rehearsal](experiments/2027-01-m4-hosted.md) as a guide.
The [storage pressure trial](experiments/2027-01-storage-latency.md)
measures launch, stop acknowledgement and observed exit separately.
Repeat the [hosted workloads](experiments/2026-12-perf.md), including TLS,
on representative Ubuntu 24.04 x86-64 and ARM64 machines and Windows 10
x86-64. Review results with the owner before setting targets
([ADR 0044](adr/0044-performance-measurements.md)).

- Set PERF-1 targets, including a trivial command from request to known
  outcome (Q75).
- Qualify the normal one-second notification target separately
  (PROC-9, [ADR 0016](adr/0016-waiting-for-completion.md)).
  Measure the distribution from `finished_at` to client receipt at idle,
  during file transfers and under workload disk activity. Compare with
  the [hosted Windows investigation](experiments/2026-12-windows-process-wait.md).

### M7. Real machines and the launcher

#### Framework API changes before Windows 10

See the [framework evaluation](review-2026-12-framework-api.md) for
the trials and the [decision register](design.md#resolved) for Q89–Q98.
Checkboxes here track implementation or the named experiment. Target
qualification is separate.

- [x] **M7.17** Optional upload parent creation (Q91, FILE-1, FILE-2).
- [x] **M7.18** Exclusive directory creation (Q89, Q90, FILE-5,
  [ADR 0032](adr/0032-file-access.md), ADR 0034).
- [x] **M7.19** [Traversal experiment](experiments/2026-12-directory-traversal.md)
  on Ubuntu ARM64 and Windows Server 2022 and 2025 (Q90, PLAT-1, PLAT-2).
  Windows tests used known junction targets.
- [ ] **M7.20 — Empty in place** (Q89, Q90, FILE-5, ADR 0032). Depends
  on M7.18 and a safe traversal design from M7.19. Add `clean`. Reject
  both options true before creating parents or changing files.
  - Expect 201 with missing parents, 200 with stale content and 200
    again on the empty directory. Include hidden and nested files,
    removable read-only files and empty child directories. Preserve root
    identity, ownership, permissions and ACLs.
  - Refuse unsafe paths and preserve external sentinels. Reject a regular
    file as the cleanup root without changing its bytes.
  - Block a child removal. Report the first failure even after partial
    progress, keep launch blocked and retry after releasing the child.
    If a reply is lost while cleanup may still be active, verify that
    the controller neither stages inputs nor automatically replays cleanup.
    An empty listing alone cannot prove completion.
- [x] **M7.21** Log baselines at the observed end before freezing cursor
  fixtures (Q94, LOG-2 to LOG-4, ADR 0033).
- [x] **M7.22** Filtered tar archives (Q95, FILE-3, FILE-4, ADR 0032).
- [x] **M7.23** Startup context (Q96, OPS-8, PRIV-1,
  [ADR 0050](adr/0050-target-inspection.md)). [Recovery checks](../acceptance/rescue_work_test.go)
  cover the running Ubuntu release and root identity. Compare a service
  account's reported user, elevation, working and temporary directories
  with a tracked child as in the [startup case](../acceptance/agent_test.go).
- [x] **M7.24** Account-available and total space for an existing
  directory (Q96, OPS-8). See the [full-volume fixture](experiments/2026-12-ubuntu-full-state.md).
- [x] **M7.25** [Portable framework exercise](experiments/2026-12-framework-workflow.md)
  on Ubuntu ARM64 with exclusive creation in both transports
  (FILE-1 to FILE-5, LOG-2 to LOG-4, PROC-2, OPS-8).

**M7.20 prerequisites.** Identify junctions without known targets and
compare them with mounted volumes on [Windows 10](experiments/2026-12-directory-traversal.md#windows-x86-64).
Use disposable fixtures with external sentinels. Check root refusal without
attempting cleanup on a live root. Check intermediate redirects, child links
and mount crossings including same-device mounts. Stop before descending
when identification is uncertain. Keep unsupported paths closed to cleanup.
Never substitute deletion and recreation. Exclude writers throughout preparation.

Preserve existing calls and wire defaults. Omit unused options, validate
before side effects and never retry with weaker options. Keep public clients
tolerant of extra fields and acceptance checks strict. Ship the
[OpenAPI contract](../api/openapi.yaml), agent, Go client and black-box
cases together. Run local and hosted Linux and Windows checks, covering
distinct transport behavior in both modes ([ADR 0022](adr/0022-acceptance-harness.md)).

#### Verify the combined workflow

Repeat `TestFrameworkWorkflow` with in-place cleanup once M7.20 is safe.
Use the Go client and `acceptance/testprog` in developer mode and over
mutual TLS. Inspect the target, prepare the workspace, upload a nested
fixture and establish a cursor outside the cleaned tree. Reject a stale
match, observe a fresh marker and save the tracked command's outcome.
Verify exact filtered tar members, resume a large file by offset and
confirm required evidence before cleanup.

Build the [portable bundle](../acceptance/bundle/README.md) from a clean
commit. Record the revision, executed cases, results and skips. Carry the
same revision into the Windows 10 run. Check locked children, junctions,
effective access and ACL preservation, case-sensitive archive selection,
rotation with open handles, account and elevation under service and
interactive launches, and volume reporting. Check inherited permissions
after recreation separately on a disposable directory. Resolve any
deferred M7.19 safety question before exercising clean on that platform.
Hosted Windows results do not close the Windows 10 checks.

**Scope boundaries.** Q92 leaves occasional tree uploads to the framework
and Q93 keeps message matching and readiness there. Q97 and Q98 inform
compatibility checks now. Update handover and direct rollback between
controller pins remain in M8 after the Q34, Q66 and Q67 work.

#### Remaining machine and launcher work

- Complete Stage 2 on Windows 10 and remaining disruptive cases on Ubuntu 24.04
  (Q68, [ADR 0022](adr/0022-acceptance-harness.md)). Build the portable
  bundle and verify ordinary cases on Windows 10 without Go or a checkout.
  For disruptive cases, verify that an external controller retains evidence
  even when the guest never returns. Check a confirmed violation, a known
  setup failure and inconclusive runs where the event or continuity of
  the assigned target cannot be established. Verify that a slow guest can
  have longer observation waits without changing command deadlines and
  that retries end within the recovery budget. Choose delivery and event
  controls when the test environment is known.
- Verify output continuity and the final outcome of a command lasting
  more than a day across reconnect, agent restart and an age sweep
  (PROC-4). Have one authenticated client wait while another stops
  a command (CONN-4).
- Exercise real reboots, hard hangs, hibernation, fast startup, logoff
  and stops by the operating system (Q47, Q52, Q54).
- Verify launch accounts and runner control after unit stop. The shipped
  Linux system unit uses `KillMode=process` ([ADR 0040](adr/0040-unit-file-keeps-runners-alive.md),
  [measurements](experiments/2026-12-systemd-unit.md), Q62, Q72).
  The [user-service experiment](experiments/2027-01-user-service.md)
  covered stop and final logout on Ubuntu ARM64 (Q51, Q72). Verify
  graphical sessions and real hardware. Document Linux
  session start (PROC-8). Address the Windows launcher service for desktop
  sessions and safe mode ([ADR 0006](adr/0006-windows-session-launcher-is-optional-component.md)).
- Check Linux desktop and recovery containment separately (Q51).
  Settle the recovery script interpreter (Q44).

#### Deployment checks

- Before shared deployment, exercise the controller's assignment policy
  after a lost start reply. Reassign the address to another trusted
  target and verify the retry cannot start work there. Check authorized credential
  renewal separately (SEC-5, Q79).
- Qualify reimaging (Q99.4b.3) and physical deployment (Q99.4b.4).
  Detached cache automation remains deferred (Q99.4b.2b.2b.2).
- [ ] **First deployment with retained state** (Q67.5c, ADR 0021).
  Complete the [state compatibility checklist](state-compatibility.md)
  before deploying. Record the immutable release, revision, formats,
  fixture directories and verification results here. Until then the
  development baselines can change through review.

### M8. Self-update

Verify startup and restart on real machines in M7 first. How the service
or launcher starts the agent determines how it can hand over control.

- **Prototype first:** the handover under a systemd unit and under the
  launcher, and how to transfer exclusive state ownership during fallback
  (Q34, Q66). The [systemd experiment](experiments/2026-12-systemd-unit.md)
  tested a stand-in. Verify real handover, fallback and a second switch
  in succession before relying on the selected approach.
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
  Check configuration and cursor compatibility, an already matching pin,
  a lost switch reply, failed self-check, fallback and restart after
  success. Verify that the workspace stays untouched until the controller
  confirms its pin. Reconcile uncertain switches before retrying.
- Fixed entry path that starts the current version.
- **Spike first:** handing over the listening port on Windows.

### M9. Startup notification

Until it exists a controller learns of a restart by asking the agent.
- Startup command and startup notification with retry (CONN-2, CONN-3,
  CONN-5). Decide how the receiver distinguishes a retry after
  a lost reply from another agent start during the same boot. Test both.
- **Decide first:** which CA verifies the remote service (Q43).
- A record of the previous agent start, and of the processes not yet
  reported as interrupted.

### M10. Release readiness

- Complete and publish the OpenAPI document.
- Provide a command-line client.
- Document macOS limitations (PLAT-2).
- Settle the license (Q20).
- [x] Complete the [documentation review](#documentation-review).

## Completed work and evidence

### Agent and controller

- **M0** established the [repository and Go client](adr/0021-repository-layout-and-client.md),
  [configuration](adr/0019-configuration.md), [agent log](adr/0020-agent-log.md)
  (OPS-3), inspection, acceptance harness and cross-platform CI.
- **M1** supports repeat-safe commands and scripts (PROC-10), detached
  runners, tracking and captured output.
- **M2** covers tree stops, deadlines and leftover children (ADR 0014,
  PROC-11), [boot identity](adr/0023-boot-identity-and-boot-mode.md) (Q45),
  restart recovery and retention. Windows assigns the job
  [at creation](experiments/2027-01-atomic-windows-job.md#runner-verification)
  and uses [conditional job termination](adr/0014-stopping-a-process.md) on runner
  loss. A [failed job accounting query](experiments/2026-12-workload-supervision.md#denied-job-accounting)
  keeps stop and timeout escalation active (PROC-5, PROC-6).
  Windows 10 qualification remains open under Q52.
- **M3** delivers resumable transfers, archives and [log following](adr/0033-following-files.md).
- **M4 contracts** include [paged lists](adr/0039-process-list-in-pages.md) (Q64),
  [disk errors](adr/0012-http-api.md), [uncapped capture](adr/0005-processes-write-output-directly-to-files.md)
  (Q61) and [wait with output](adr/0043-wait-and-output-on-start.md) (PROC-12).
- **M5** covers [mutual TLS](adr/0008-mutual-tls.md) with separate CAs,
  [credential replacement](adr/0041-replaced-certificates-apply-to-new-connections.md)
  and [HTTP/1.1](adr/0037-http-1-1-only.md) (SEC-8, Q57, Q70, Q73, Q74).
  Dual-mode tests cover transfers, streams and recovery. Simulated
  reboots use developer mode. PERF-1 includes TLS and credential costs.
- **M6** delivered the [first Python controller](adr/0045-first-controller.md).
  M6.1 runs commands, M6.2 follows output and logs with
  [heartbeats](adr/0046-live-stream-heartbeats.md), M6.3 transfers files
  and M6.4 recovers across restarts. M6.5 evaluated the API (Q35, Q79
  to Q86). M6.6 records the outcome before collecting streams independently
  and omits inline output on later waits and recovery probes in default
  mode (Q86, PROC-4, PROC-12, LOG-1, REL-4).

### M7 evidence

**Ubuntu Stage 2 repeat.** Both architectures passed the
[ordinary suite and service recovery](experiments/2027-01-ubuntu-stage2.md)
at the same revision, including the framework workflow and both upload
ownership cases (Q68, QA-1, PLAT-1, FILE-1, REL-4).

**Portable and disruptive tests.** M7.1 settled Stage 2 (Q68), M7.2
built the portable bundle and M7.3 separated infrastructure waits from
command deadlines. M7.4 tested the [reboot controller](adr/0047-disruptive-reboot-controller.md)
against a scripted HTTPS target. The following guest results apply to
Ubuntu 24.04 ARM64.

| Slice | Evidence and limits |
| --- | --- |
| M7.5 | [Portable suite](experiments/2026-12-ubuntu-arm64-bundle.md) without Go or a checkout. Full-disk and two ownership cases skipped. |
| M7.6, M7.7 | [Forced restart](experiments/2026-12-ubuntu-reboot.md) and [controller rehearsal](experiments/2026-12-ubuntu-rehearsal.md). |
| M7.8 | [Forced reboot](experiments/2026-12-ubuntu-rel2.md) verified continuity, changed boot identity and the original outcome (REL-2). |
| M7.9 | [Orderly reboot](experiments/2026-12-ubuntu-graceful.md) recorded exit 143. The [Q88 rerun](experiments/2026-12-ubuntu-graceful.md#q88-rerun) verified preservation of that outcome (Q72). |
| M7.10 | [Guest non-return](experiments/2026-12-ubuntu-nonreturn.md) verified host evidence only. The process was unverified and REL-2 inconclusive. |
| M7.11, M7.15 | Shipped systemd unit, [service recovery](experiments/2026-12-ubuntu-systemd.md) and [unattended startup](experiments/2026-12-ubuntu-service-boot.md) (ADR 0048, REL-3, REL-4, OPS-1). |
| M7.16 | [Full-volume recovery and upload failure](experiments/2026-12-ubuntu-full-state.md) including lock and verdict failures (Q61, ADR 0029). [Cgroup trials](experiments/2026-12-cgroup-full-state.md) cover deadline, runner loss and release under storage pressure (ADR 0052). [Capture trials](experiments/2026-12-capture-storage.md) compare output placement, retained files and concurrent writers (ADR 0005). |

**Retained state.** M7.12 enforces [exclusive state ownership](adr/0049-state-ownership.md)
(Q66). M7.13 reserves readable request IDs after record damage. M7.14
bounds process replies and diagnostics (Q81). See the
[framework checklist](#framework-api-changes-before-windows-10) for M7.17–M7.25.

- Q67.1 [reproduced duplicate execution](experiments/2026-12-request-recovery.md).
  Q67.2 publishes prepared records atomically. Q67.3 blocks new work
  after incomplete recovery ([ADR 0027](adr/0027-start-requests.md)).
  Q67.4 binds the [runner release](adr/0009-per-process-runner.md)
  before execution (PROC-2, REL-2, REL-4, OPS-2).
- Q67.5a checks [process fixtures](../acceptance/testdata/processes/README.md).
  Q67.5b checks [cursor fixtures](../internal/follow/testdata/compatibility/README.md)
  and idle switches between builds of the same source. Q67.5c checks
  fixture generations. Actual release pairs remain in [M8](#m8-self-update).

**Linux containment.** Q51 [reproduced surviving children](experiments/2026-12-linux-process-tree.md)
(PROC-5, PROC-6, PROC-11). Q51.1 [tested delegated groups](experiments/2026-12-linux-command-cgroups.md).
Q51.2 settled [containment](adr/0051-linux-command-containment.md).
Q51.3a implements placement and termination and Q51.3b integrates admission,
service delegation and reporting.

- Q51.4a [measured runner loss](experiments/2026-12-linux-cgroup-recovery.md)
  and settled [recovery](adr/0052-linux-cgroup-recovery.md). Q51.4b records
  [durable ownership](experiments/2026-12-linux-cgroup-ownership.md) and
  Q51.4c recovers abandoned groups. See Q51.4d.1
  [completion and cleanup](experiments/2026-12-linux-cgroup-cleanup.md)
  and Q51.4d.2 [admission and readiness](experiments/2026-12-linux-cgroup-admission.md).
- Q51.5a established [delegated CI](experiments/2026-12-linux-delegated-ci.md)
  for root and ordinary accounts. Q51.5b.1 covers descendants, Q51.5b.2a
  controller recovery and Q51.5b.2b standalone refusal and management.
  [Startup and admission probes](experiments/2026-12-cgroup-startup.md)
  reproduced both failure symptoms seen during qualification.
  Q51.5b.3a and Q51.5b.3b verify service replacement with active commands,
  replay, concurrent trees, independent stops and cleanup under both accounts.

**Target continuity.** Q79.1 [measured retries](experiments/2026-12-target-continuity.md).
Q99.1 exposes [serving identity](adr/0053-serving-instance-identity.md),
Q99.2a binds starts and Q99.2b checks [replacement and renewal](experiments/2026-12-command-transition-ci.md).
Q99.3 tests [refusal and uncertain outcomes](experiments/2026-12-controller-recovery-ci.md)
in Python. Q99.4a covers [independent recovery](recovery.md)
and [its hosted cost](experiments/2026-12-independent-recovery-ci.md).

- Q99.4b.1 verified [shared cache](experiments/2026-12-recovery-roots.md)
  across Ubuntu 24.04 and 26.04 guests. Q99.4b.2a added opt-in
  [service qualification](recovery-qualification.md) with
  [three runs](experiments/2026-12-rescue-service.md).
- Q99.4b.2b.1 measured [storage failures](experiments/2026-12-storage-failures.md).
  Q99.4b.2b.2a added the [mount guard](operations.md#ubuntu-with-persistent-state)
  and [tested four faults](experiments/2026-12-storage-guard.md).
  Q99.4b.2b.2b.1 automated [three faults](recovery-qualification.md#storage-faults)
  on both guests ([results and costs](experiments/2026-12-storage-guard.md#automated-storage-faults-q994b2b2b1)).
  Python tests cover inspection across service loss and return.

### Supported Python client

Q87.1 defines the [supported interface](adr/0054-python-client.md).
Q87.2a tests [inspection and version checks](../python/README.md) on
Python 3.14 and 3.15 on Linux and Windows. Q87.2b uses the same installed
wheel for the consumer and [example controller](../examples/controller/README.md).

- Q87.3a submits immutable commands and waits. Q87.3b.1 manages processes
  and Q87.3b.2 reads output by offset (OPS-6, PROC-3). Q87.3c.1 classifies
  communication failures, Q87.3c.2 isolates stream failures and Q87.3c.3
  verifies command recovery across restart.
- Q87.4a inspects files and SHA-256 checksums. Q87.4b manages directories.
  Measurements cover
  Q87.4c [resumable reads](experiments/2026-12-python-file-reads.md),
  Q87.4d [verified uploads](experiments/2026-12-python-file-writes.md),
  Q87.4e [archives](experiments/2026-12-python-archives.md) and
  Q87.4f [combined workflows](experiments/2026-12-python-file-workflow.md).
  The [artifact collection trial](experiments/2027-01-artifact-collection.md)
  compares selected archives with individual reads and checks retries
  after a denied read, downloader loss and same-size file replacement.
- Q87.5.1 follows [captured output](experiments/2026-12-python-live-output.md) (LOG-3).
  Q87.5.2.1 collects [log batches](experiments/2026-12-python-log-collection.md)
  and Q87.5.2.2 [follows continuously](experiments/2026-12-python-live-logs.md).
  Q87.5.3 integrates live collection and independent recovery in the example.
- Q87.5a.1 evaluates a [local workload](workload-events.md#local-workload-example)
  (ADR 0055). Q87.5a.2a runs it remotely, Q87.5a.2b.1 collects live and final
  evidence and Q87.5a.2b.2 isolates ordered callbacks from supervision.
  Both collection modes [recheck delayed cgroup cleanup](experiments/2026-12-workload-supervision.md#framework-cleanup-reconciliation)
  on the same process (PROC-2, PROC-6, PROC-11, QA-1).
  Separate [nested timeout trials](experiments/2026-12-nested-timeouts.md)
  investigate operation cleanup and sibling isolation (PROC-5, PROC-6, PROC-11).
  Q87.5a.2c simulates [planned disconnects](workload-events.md#planned-disconnects)
  with real acknowledgment writes (Q100, ADR 0056).
  A [separate framework trial](experiments/2027-01-repeated-disconnect.md)
  verifies two grants in one invocation, including replay, expiry during
  a delayed inspection and an unrelated outage after verified recovery.
- Q87.6a verifies operation coverage, concurrency and worker isolation.
  Q87.6b and Q87.6c exercise [recovery and failure reporting](workload-events.md#qualification-against-a-real-agent)
  against real agents (QA-1). The installed workload example also exercises
  read-only recovery after a first submission outlasts the controller
  deadline and reconciliation (PROC-2, PROC-6).

The Q87.4 and Q87.5 reports link to temporary measurement workflows.
Each runner used one Python version, so the results cannot isolate the
effect of Python version. To check the [current consumer](../python/tests/consumer.py),
run the [installed-wheel checks](../python/README.md#run-checks) and
verify that both subtests below pass under `TestPythonClient`.

- `consumer/files` covers file reads, uploads, archives and finite log collection.
- `consumer/commands` covers the combined file workflow, live output and
  continuous log following.

### Release qualification

M10.1 assembles the wheel and binaries [from one revision](adr/0054-python-client.md#packaging-and-release).
M10.2a verifies the files on a native host and M10.2b qualifies the same
candidate across the hosted matrix. M10.3a queues main builds and requires
`check`. M10.3b [publishes the qualified files](release.md).

M10.4a [rehearsed installation](experiments/2026-12-installation.md)
on Ubuntu ARM64 using the [installation guide](installation.md).
For M10.4b the [installation workflow](../.github/workflows/verify-installation.yml)
at `ef2e883` verified [v0.1.3](https://github.com/bhilton/remote-agent/actions/runs/52787862293)
and [v0.1.4](https://github.com/bhilton/remote-agent/actions/runs/52788957576).
Both runs passed installation, command recovery and teardown on
Ubuntu 24.04 (x86-64 and ARM64) and Windows Server 2022 x86-64.

### Developer commands

The [root Makefile](../Makefile) provides local checks and equivalent
Linux CI steps. Windows uses native commands. CI owns runner setup,
privileged tests, qualification and publication.

## Documentation review

DOC-6 covers requirements and history. DOC-7 checks how readers find
and use the guides, contracts and supporting evidence.

- [x] **DOC-6a** Consolidate roadmap status and remaining work.
- [x] **DOC-6b** Review requirements, architecture overlap and testing
  strategy in `design.md`.
- [x] **DOC-6c** Reconcile [open questions](design.md#6-open-questions)
  with decisions, implementation and outstanding validation. Preserve
  stable question numbers.
- [x] **DOC-6d.1** Consolidate the [framework trials](review-2026-12-framework-api.md)
  and retire the implementation tracker.
- [x] **DOC-6d.2** Consolidate the [post-M3](review-2026-12-after-m3.md)
  and [simplicity](review-2026-12-simplicity.md) findings and decisions.
- [x] **DOC-6e.1** Audit agent and platform decisions, including the ADR
  template and superseded records.
- [x] **DOC-6e.2** Audit ADRs 0021, 0022, 0045, 0047 and 0054–0056 for
  controller, client, repository and acceptance decisions.
- [x] **DOC-6e.3a** Audit the 13 defect and platform reports covering
  Windows behavior, stop publication, runner exit, request recovery,
  journal writes, log following and directory traversal.
- [x] **DOC-6e.3b.1** Audit the eight Linux containment reports covering
  process groups, command cgroups, recovery, costs and hosted CI.
- [x] **DOC-6e.3b.2** Audit the ten systemd and Ubuntu qualification
  reports.
- [x] **DOC-6e.3c.1** Audit the six target continuity, CI measurement
  and framework integration reports.
- [x] **DOC-6e.3c.2** Audit the four reports on recovery roots, rescue
  service and storage.
- [x] **DOC-6e.3d.1** Audit the seven Python client measurement reports.
- [x] **DOC-6e.3d.2** Audit the performance and installation reports.
- [x] **DOC-7a** Check readership, purpose, navigation and tooling references.
  The 131 Markdown paths at `ef2e883` became 138 at `517e98a` with two new
  guides, six new experiment reports and one framework review consolidated
  in DOC-6d.1. All 138 serve a distinct purpose, including the `CLAUDE.md`
  alias and tool-specific instructions.
- [x] **DOC-7b** Follow the operator and framework developer guides from
  the [README](../README.md) through deployment and client integration.
- [x] **DOC-7c** Walk through development and maintenance tasks as a
  contributor and a maintainer.
- [x] **DOC-7d** Render diagrams, verify examples from their stated starting
  points and recheck links, anchors and consistency across guides.

### Reviewed guides

DOC-1 covers the [README](../README.md) and its reader paths.
DOC-2a separates [deployment](operations.md) from [configuration](configuration.md).
DOC-2b covers [maintenance](operations.md#maintain-the-agent) and
[troubleshooting](operations.md#troubleshoot-the-agent).
DOC-3a covers the [first Python command](../python/README.md#run-a-command)
and [worker recovery](../python/README.md#recover-after-worker-termination).
DOC-3b covers [file transfers, streaming and evidence](../python/README.md#choose-an-evidence-collection-method).
DOC-3c covers [workload integration](workload-events.md).
DOC-4a covers [command supervision and recovery](architecture.md).
DOC-4b covers [HTTP integration](api.md).
DOC-5a covers [development and testing](../README.md#development).
DOC-5b covers [dependency review](dependencies.md) and [releases](release.md).
DOC-5c covers [coding-agent guidance](../AGENTS.md) and the shared
[development workflow](development-workflow.md).

## Repository review

Check which tasks depend on each file before proposing a change or removal.

- [x] **REPO-1a** Tooling, packaging and infrastructure.
- [x] **REPO-1b** [Tests, examples, experiments and fixtures](review-2026-12-repository-tests.md), including
  the portable suite, installation helpers and fixture `.gitattributes`.
- [x] **REPO-1c** [Production code and dependencies](review-2026-12-repository-production.md).
