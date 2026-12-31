# 0022. The acceptance suite is a Go test package that starts its own agents

- **Status:** accepted
- **Date:** 2026-12-07

## Context
ADR 0015 asks for one command that builds the agent, starts it locally and
runs the suite, natively on each operating system. A stock Windows machine has
no `make` and no POSIX shell. Many cases kill and restart the agent, change its
boot identity or switch its security mode, so they cannot share one agent.
Development happens on macOS, while every milestone must pass on Linux and
Windows.

## Decision
Run the Go acceptance package with `go test ./acceptance/...` or as
part of `go test ./...`. See [Development](../../README.md#development)
for the full checks, including Python.

### Starting agents

Build once in a temporary directory. Each case starts its own agents with
isolated [configuration](0019-configuration.md) and state. Use port 0 so
the OS allocates the port at bind time.

The agent publishes [`agent/listen.json`](../configuration.md#what-the-agent-writes)
under its state directory by atomic rename and leaves it on exit.
The local harness must identify the launch before using the endpoint.

1. Read any previous record before launch. Only a missing file counts
   as absent. Malformed content is a failure.
2. Require both the launched PID (the active service's main PID for
   systemd) and a change in address, PID or start time. A
   [PID can recur](../experiments/2026-12-windows-listen-restart.md),
   ports can repeat and clocks can move backwards. If all fields repeat,
   time out.
3. Use the published IP and actual port. For either wildcard address
   (`[::]` or `0.0.0.0`), connect to `127.0.0.1` on that port.
   Reject a mismatch between the first successful `GET /v1/agent`
   and the record's `started_at`.

### Checks (QA-1)

Each case names its requirements or ADRs with `covers`. Validate Go
harness responses against [OpenAPI](../../api/openapi.yaml), including
direct connections. Reject unlisted fields and validate follow frames
line by line. Keep the validator dependency in acceptance.

### Completion latency (PROC-9)

Exercise one pending wait in the parallel suite. Hold the command behind
a gate after observing the request write. Reject early replies and
repeated writes. The write cannot prove subscription. A 10s watchdog must
expire before the 30s server wait could return a final record and hide a
lost notification.

Run the [portable timing case](../../acceptance/bundle/README.md#qualify-completion-latency)
alone on each hosted test runner because concurrent disk activity can
delay journal publication. Require all five samples per mode to fall
within 0 to 1s from `finished_at` to receipt ([ADR 0016](0016-waiting-for-completion.md)).

### Python integration (ADRs 0045 and 0054)

In a separate uncached Go run, install
[one client wheel](0054-python-client.md) in a fresh environment for the
consumer and both examples. Workspace imports can hide packaging errors
and Go's test cache misses Python changes. The harness provisions
temporary credentials and checks results. Python makes independent HTTPS
requests outside Go's validating transport. Require this exercise on
hosted Linux and Windows runners.

### Which cases run in both modes (QA-1)

When adding a case, ask what could change when the same HTTP/1.1 request
travels over mutual TLS ([ADR 0037](0037-http-1-1-only.md)).

- Run a representative case in developer mode and under mutual TLS for
  each distinct way the API uses a connection. Cover concurrent requests,
  waits, uploads, resumed downloads, archives, live output, framed log
  streams, idle connections and reconnecting after an agent restart.
  Check the reported mode, HTTP errors and the browser rules that apply
  in both modes ([ADR 0034](0034-requests-from-a-browser.md)).
- For an upload shorter than its declared length, call `CloseWrite` on
  the TCP connection in developer mode and on the TLS connection after
  the handshake under mutual TLS. The client must still be able to read
  and check the HTTP error, which a full close would prevent.
- If an existing case already exercises that exchange in both modes,
  run additional variants once. Examples include process tree cleanup,
  file permissions and which rotated file a cursor identifies.
- Run a case that depends on a particular mode only there. Simulated
  boot identities need developer mode. Certificate replacement needs
  mutual TLS. Command-line and harness checks run once.

Each selected case runs one test body as `dev` and `tls` subtests in
sequence. The parent runs in parallel with other cases so adding a mode
does not double the number of concurrent agents. Each TLS subtest uses
its own throwaway credentials across starts. Absolute credential paths
leave the choice of state to the case. A process restart needs the same
state, while resuming a cursor with fresh state shows that the cursor
alone carries the information needed to resume.

### Stage 2 on virtual machines (Q68, QA-1, PLAT-1, M7.2)

Run ordinary cases inside the guest so paths refer to its filesystem and
the test survives agent restarts. The
[portable suite](../../acceptance/bundle/README.md) needs neither Go nor
a checkout. Stage 1 builds locally. Use a controlled executable for
program lookup so both stages exercise the same behavior.

- Keep source checks in Stage 1 and in the builder's explicit list.
  Check for a clean tree including untracked files and the same HEAD
  before and after building. Record the full commit in the suite and
  `revision.txt`. Build without cgo and set executable modes in the
  archive so cross-builds preserve permissions.
- Package the agent, suite, `testprog`, OpenAPI, requirements and ADRs
  together. Include the matching Linux unit for the opt-in
  [REL-4 lifecycle test](../../acceptance/bundle/README.md#linux-service-restart-case)
  shared with CI (ADR 0048). Separate delivery risks version skew.
- Use `acceptance_bundle` to exclude builds, source checks, Python,
  performance exercises and disruptive host cases. Preserve platform
  checks, short mode and disposable volume opt-ins. Resolve inputs
  beside the executable and check them before running. Print the revision
  and preserve Go flags, output and exit status. Each case checks its
  references. Setup checks cannot detect every valid file substitution.
- In CI extract outside the checkout and run elsewhere without Go on
  PATH. Run all ordinary cases on Ubuntu x86-64 to expose dependencies
  and selected cases on ARM64 and Windows to catch platform differences.

### Ordinary suite waits (M7.3, QA-1, PLAT-1)

Both stages use the same
[observation limits](../../acceptance/bundle/README.md#running-on-a-slow-target).
Reject invalid durations before setup. The 24h ceiling catches mistakes
in test limits. Omission keeps each default. Extending the suite deadline
alone leaves inner waits unchanged.

An explicit request or identity probe limit spans all phases, including
dial and handshake where applicable. Bound nested operations, pauses and
retries by the remaining parent budget and respect cancellation. Reserve
cleanup and reporting time at case start. Bound cleanup even after case
cancellation or forced termination.

Keep retry eligibility and the original 20ms observation and 10ms helper
gate polling intervals. Beyond the original allowance double pauses up
to 1s to limit traffic. Preserve execution deadlines, grace periods,
heartbeats, deliberate observation windows and the 10s server wait on
repeated completion requests.

Expiry alone cannot establish startup refusal or helper exit. Distinguish
a replacement listener by its reply and allow for a deliberately silent
listener. Pass an explicit helper allowance through `testprog steps`
and its children as `-await-timeout`, keeping it out of the environment
and argument inspection. Each gate can span several operations and gets
its own allowance. Removing the marker directory ends the wait. Check
the expiry diagnostic beside the gate during cleanup so a helper timing
out during grace cannot masquerade as a runner kill.

Report elapsed time, allowance, limiting parent, identifiers, attempts
and last observation or error as available. Mark truncated stderr.
Avoid extra diagnostic requests or copying output history.

### Evidence for disruptive cases

An external controller survives guest loss. Follow
[ADR 0047](0047-disruptive-reboot-controller.md) for incremental host
evidence, paced recovery under one deadline and independent event and
assignment checks (Q79). Each case defines its own proof and bounded
diagnostics. A boot ID can be empty and identifies at most an OS session
(ADR 0023). Agent restart, hibernation and Windows fast startup can
preserve it. REL-1 remains best-effort local capture.

### Results of disruptive cases

The controller records the result and evidence outside the guest. Only a
pass satisfies the case.

| Result | Evidence |
|---|---|
| Passed | The intended event occurred and the observed behavior met the contract. |
| Failed | The intended event occurred and the observed behavior violated the contract. |
| Infrastructure error | A known problem with the test environment prevented execution or evaluation. |
| Inconclusive | The evidence cannot establish the event or whether the contract was met. |

A lost connection or an expired wait alone proves neither a reboot nor
an agent defect. For example, a rejected VM management request that
prevents a reboot is an infrastructure error. If contact is lost and
the controller cannot establish whether the machine rebooted, the case
is inconclusive. After a confirmed reboot, reporting a previously running
process as still running violates REL-2.

### Guest non-return (M7.10)

Judge the external controller separately from the unavailable process.
Require independent confirmation that the assigned guest stopped, no
observed return through the recovery deadline, bounded expiry and a
complete, readable host journal. Only then can the controller case pass.
Record the process outcome as unverified and REL-2 as inconclusive. An
unexpected return, uncertain assignment or missing evidence prevents a
pass. This case establishes neither a hard hang nor the durability of
data on the guest.

Use the separate [TestUbuntuNonReturn opt-in](../experiments/2026-12-ubuntu-nonreturn.md#repeat)
with the assignment and preparation safeguards of ADR 0047. After
verifying the running workload, record intent on the host and issue
`limactl stop --force NAME` once. This can lose guest data. Never repeat
an uncertain stop or start the guest during observation. The command's
exit status alone cannot confirm the outage.

Observe the assigned instance through Lima independently of the stop
command. Use the reboot controller's bounded retry schedule through
the recovery deadline. Record every attempt and error on the host.
Require at least two observations of `Stopped`, including the last
observation. If Lima reports `Broken` or a temporary
management failure prevents an observation, retry within the same budget
while assignment remains certain. A later `Stopped` clears the gap.
If the deadline expires with only one confirmation or an unresolved gap,
the controller result is inconclusive.

`Stopping` is transitional. Lost connectivity alone cannot confirm a
stop. Once the guest has been observed stopped, either `Starting` or `Running`
prevents a pass even if it stops again. Stop guest operations immediately
on loss of assignment. A brief return between observations can escape
detection.

Use `-recovery-timeout` (default 5m). Start one monotonic deadline
immediately before recording stop intent. The stop request, observations
and pauses share that budget. Confirming the stop never resets the clock.
Earlier cancellation or expiry of a shorter parent deadline cannot count
as observing the full window.

Finalize the controller verdict and close the host journal while the
guest is still offline. Record which resources may remain. The case
must be able to finish even if restoration is impossible.

[Restore separately](../experiments/2026-12-ubuntu-nonreturn.md#separate-restoration)
after checking the journal and assignment. Authenticate the original
SSH key and verify the persistent marker before removing only this
run's resources. Return the VM to its original state and report any
restoration failures separately. The verdict stands.

### Required check (M10.3a, QA-1, OPS-2)

Give branch protection and release publication one result named `check`.
List each required job as a direct dependency, including assembly and
qualification. A skipped job can satisfy branch protection, so run the
gate even after a failure and accept only successful results. Include the
shipped-code scan from [ADR 0024](0024-dependencies-and-cgo.md). The
wider scheduled and manual scans run independently.

Cancel superseded builds of a pull request. Queue the complete main
workflow because each push supplies a release candidate and overlapping
builds compete for the same runners. GitHub allows up to 100 waiting
runs. Queue order follows arrival at the concurrency group and can
differ from commit order.

### Developer commands (QA-1, PLAT-2)

Keep a single Makefile at the repository root. Share Go formatting and
release tooling checks with Linux CI. Keep mixed-platform jobs
independent of Make so Windows needs no extra tooling and each project
retains its own result.

Check Python projects separately because test modules can share a
name. Serialize their commands because uv manages one environment
for the workspace. Keep release assembly outside ordinary development
checks because it requires the files of a clean commit.

### Where it runs

[Hosted CI](../../.github/workflows/ci.yml) runs the suite on Ubuntu
24.04 x86-64 and ARM64 and Windows Server, and cross-builds every target.
Unavailable hosted macOS runners can cancel jobs without testing the
change. Keep macOS build and vet in CI and run tests locally (PLAT-2).

## Alternatives considered

- An orderly stop gives the guest time to prepare for shutdown. A forced
  stop tests the evidence the host already holds when the guest vanishes.
  Network isolation leaves the guest running and tests a different event.
- Failing the non-return test whenever the process outcome is unknown
  would require manual inspection to distinguish correct handling of
  guest loss from a controller that lost its evidence.
- **Configure each wait separately or share one limit.** Individual
  switches expose implementation details. One limit delays detecting
  unrelated failures when only one kind of operation is slow.
- **Environment variables or a configuration file.** Commands can inherit
  the former and a guest would need another file for the latter.
- **Select prebuilt execution by inspecting adjacent files.** An incomplete
  package could trigger a build on the guest.
- **Hash every file on every run.** This adds a complete read even for one
  selected case. Transfer verification can happen at delivery.
- **Build from a separate Git snapshot.** This avoids requiring a clean
  checkout but copies the tree for each build.
- **Scale every duration together.** This changes the deadlines being
  tested as well as the time available to observe their effects.
- **Collect evidence only at the end or mirror all output.** The first
  loses observations when a guest disappears. The second consumes
  bandwidth and storage even when a small marker would suffice.
- **Report only pass or fail for disruptive cases.** This would group
  agent defects with failures of the test environment and gaps in the
  evidence, which need different investigations.
- **Build inside each guest.** This requires a checkout and a toolchain
  and repeats compilation on machines reserved for testing.
- **Embed the reference documents in the test binary.** Packaging the
  files directly lets both stages use the same readers.
- **Run every case outside the guest.** Replacing the agent startup
  helper would still leave cases reading and writing paths on the wrong
  machine. Remote access to those files would add work to ordinary cases.
- **Resume every disrupted case inside the guest.** A checkpoint can
  help after a reboot, but a guest that stays down cannot report that
  the test failed to finish.
- **Repeat every applicable case in both modes.** Both modes use the same
  HTTP version and handlers. Repeating every operating system and storage
  variant would add process starts and deliberate waits to both the
  ordinary and race runs on every target. Checking authentication alone
  would leave streaming, interruption and recovery untested under TLS.
- **A makefile or shell script.** Not available on stock Windows, and it would
  be a second way to run the tests.
- **One agent shared by the whole run.** Faster to start, but restart and
  reboot cases would disturb every other case.
- **The suite picks a free port and passes it to the agent.** Another process
  can take the port before the agent binds it, which makes cases fail at
  random.
- **The agent prints its address on stdout.** Only the process that started
  the agent can read that. An agent started by a launcher or a startup
  mechanism has no such reader.
- **Self-hosted Windows 10 runners from the start.** The exact baseline, but
  hardware to maintain before there is much to test.

## Consequences
The ordinary Go suite runs independently of installed-wheel integration.
A stale listen file can survive a crash. Every launcher needs a freshness
check. Windows Server can miss Windows 10 differences until Stage 2.
Developers cover macOS locally, so clean-machine issues may escape
review. Linux and Windows remain the milestone gate (PLAT-1, PLAT-2).
Agent restarts exercise REL-4. A real reboot needs a surviving observer
to establish REL-2.
