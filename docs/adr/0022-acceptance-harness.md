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
**The command** is `go test ./acceptance/...`. Plain `go test ./...` runs the
suite together with the unit tests.

**Starting agents.**
- The suite builds the agent binary once per run, into a temporary directory.
- Each case starts the agents it needs through one helper. The helper writes a
  configuration file ([ADR 0019](0019-configuration.md)) with a temporary
  state location and port 0, so the operating system chooses the port. Cases
  are independent and can run in parallel.
- When an agent is serving, it writes `state/agent/listen.json` with the
  address it is bound to, its process ID and its start time. The file is
  written under a temporary name and renamed, so a reader never sees part of
  it. It is part of the documented contract:

  ```json
  {"address": "127.0.0.1:50123", "pid": 4312, "started_at": "2026-12-07T10:15:00.123Z"}
  ```

  - `address` is an IP address and the real port, also when the
    configuration asked for port 0. An agent that listens on every interface
    writes the unspecified address, `[::]:8443` or `0.0.0.0:8443`; a reader
    on the same machine connects to the loopback address with that port.
  - `started_at` is the value that `GET /v1/agent` reports.
  - The agent does not remove the file when it stops. The next agent that
    serves from the same state location replaces it.
- Before launching an agent, the helper reads any existing listen record.
  Only a missing file counts as no record. Wait for a different record
  naming the launched PID. The systemd fixture knows the previous record
  and checks the replacement against the active service's main PID.
  A change in any of address, PID or start time distinguishes the records.
  [A PID can recur](../experiments/2026-12-windows-listen-restart.md),
  a port can be reused and the clock can move backwards. If all three
  fields repeat, the helper cannot distinguish the launches and times out.
- Before returning the client, check that the first successful
  `GET /v1/agent` reports the selected record's start time. A mismatch
  means the endpoint does not match the observed launch.

**Checks.**
- The suite checks every response against `api/openapi.yaml`. It may use a
  third-party library to do so. That library is used by the suite only.
- Each case names the requirement IDs it covers.

**Completion latency (PROC-9).** Keep the functional wait case in the
parallel suite. Run the [portable timing case](../../acceptance/bundle/README.md#qualify-completion-latency)
by itself on each hosted test runner. Require all five samples in each
mode to meet [ADR 0016](0016-waiting-for-completion.md). Running it in
the parallel suite would mix notification latency with unrelated disk
activity.

**External controller exercise (ADR 0045).** A separate invocation of
the Go harness starts an agent with temporary credentials and runs the
Python controller as a subprocess. Go checks its results and retains
OpenAPI validation for Go exchanges. Python makes its own HTTPS requests
outside that transport so the exercise exposes independent interpretations
of the contract. Hosted Linux and Windows jobs require this exercise with
Go test caching disabled. Ordinary Go tests still require only Go.

**Which cases run in both modes (QA-1).** When adding a case, ask what
could change when the same HTTP/1.1 request travels over mutual TLS
([ADR 0037](0037-http-1-1-only.md)).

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

**Stage 2 on virtual machines (Q68, QA-1, PLAT-1).** Ordinary cases
run inside the guest. They use its file system, start local agents and
can observe an agent restart because the test process stays alive.

For each target OS and architecture, the build machine packages the
agent, the compiled Go acceptance suite and `testprog` from one revision.
The bundle includes that revision's identifier, `api/openapi.yaml`,
`docs/design.md` and the ADR files used by `covers`. This keeps response
validation and requirement checks tied to the binaries under test.
The guest needs neither a source checkout nor Go.

Linux bundles include the shipped systemd unit from that same revision.
The REL-4 case runs inside the guest because restarting the service
leaves the test process alive. Use the same case in Linux CI and on the
guest, with explicit opt-in through `REMOTE_AGENT_SYSTEMD=1`
([ADR 0048](0048-headless-linux-service.md)). Delivering the unit
separately could pair the suite with a different revision of the unit.

The build machine checks source imports and dependencies. Functional
tests of program lookup use a controlled executable on the agent's
search path so they can exercise lookup without an installed Go command.
Stage 1 keeps building the programs locally.

**Portable execution (M7.2).** A Go command under `acceptance/bundle`
runs the import and dependency tests before packaging.
Stage 1 also runs these tests. Check for a
clean Git checkout (including untracked files) and the same HEAD before
and after building so local edits cannot silently inherit a commit ID.
Record the full commit in `revision.txt` and in the compiled suite.
Build without cgo and write a tar.gz archive with explicit executable
modes so a cross-build preserves Unix permissions.

The `acceptance_bundle` build tag selects a suite with no build step.
It excludes the source checks, Python controller and performance exercises.
Keep platform checks, short mode and the disposable full-volume opt-in.
Resolve files relative to the suite executable. Before running cases,
check the binaries, revision, API document, requirements and ADR directory.
Print the revision and preserve Go test output, flags and exit status.
Each case still checks its own references. These checks diagnose setup
errors. They cannot detect every substitution of a valid file.

Hosted CI extracts outside the checkout and runs from another directory
without Go on PATH. Run all ordinary cases on Ubuntu x86-64 to catch
new dependencies and selected cases on Ubuntu ARM64 and Windows to
check platform differences without tripling every full suite run.

An external controller owns each case that can stop or suspend the
test process, including a real reboot or a hang. It records evidence
outside the guest, coordinates the event and decides the result even
if the guest never returns. It observes the agent through the same
public contract as the local suite (ADR 0015) and checks agent responses
against the matching OpenAPI document.

**Evidence for disruptive cases.** Record essential observations as
they arrive. The guest may never return.

- Before requesting disruption, save the case, revision, target assignment,
  boot identity, relevant request and process IDs, observed starting state
  and expected outcome outside the guest.
- Record the requested action, times, independent observations of the
  event, connectivity changes and errors as available.
- On recovery, establish continuity of the assigned target before using
  its boot identity, process outcome and relevant responses as evidence
  (Q79). A boot ID identifies an OS session and can be empty (ADR 0023).
  It cannot identify the assigned target.

Each case specifies what confirms its event independently of the behavior
being tested and what additional diagnostics to collect when available.
Requesting an event does not prove it happened. For example, a test of
boot identity needs independent evidence that the guest rebooted.
A reboot changes the boot ID when available. An agent restart leaves
it unchanged. Hibernation and Windows
fast startup can preserve it. Keep diagnostic collection bounded to
avoid copying large outputs or changing the workload through repeated
requests. REL-1 remains best-effort local capture.

**Waiting on slow targets.** Keep Stage 1 defaults. Stage 2 allows
bounded, configurable waits for startup, shutdown, requests, process
completion and helper synchronization. A longer suite timeout alone
cannot extend these inner waits. Pace retries and keep them within the
case's configurable recovery budget so an unreachable guest cannot
keep a case open indefinitely. Record the evidence available at expiry.

Keep the timing of the contract under test intact. For example, a slow
simulator may need more time to report what happened to a command with
a one-second deadline. The test still requests a one-second deadline.

**Ordinary suite waits (M7.3, QA-1, PLAT-1).** Both stages use the
same optional Go duration flags. Reject invalid values before setup,
including zero, negative durations and values over 24 hours. This ceiling
catches mistakes in individual observation limits. It places no limit on
production commands. Omission preserves each existing allowance.

| Flag | Scope | Default allowances |
| --- | --- | --- |
| `-startup-timeout` | Listen file and API readiness, separately | 30s each |
| `-shutdown-timeout` | Shutdown and startup refusal | 30s |
| `-request-timeout` | HTTP, raw connections, TLS and streams | 10s to 60s by operation |
| `-process-timeout` | Start observation, completion and age removal | 60s |
| `-helper-timeout` | Markers, helper identity and each gate | 10s per identity phase, 60s per marker or gate |

An explicit value replaces the allowances in its category, including
client dial and handshake limits for requests. A nested wait gets at most
the remaining parent budget. An explicit raw request or identity
probe budget spans all its phases. An attempt cannot restart the budget.
Cancel observations and pauses with the case. At case start reserve the
smaller of 10s and 10% of the remaining Go test time for reporting and
cleanup, if the suite has a deadline. Cleanup can use that reserve even
after case cancellation. Bound the wait after forced termination too.

Keep retry eligibility unchanged. Preserve 20ms observation polling and
10ms helper gate polling through the original allowance. When extended,
double the pause after that allowance on each subsequent poll up to 1s
to limit repeated requests and disk access. Keep the ten-second server
wait for repeated completion requests. Preserve notification bounds,
execution deadlines, grace periods, heartbeat requests and deliberate
observation windows. Infrastructure expiry cannot establish a rejection
or prove a helper exited. Keep the deliberate silent listener check and
distinguish a replacement listener by its reply.

Pass an explicit helper allowance to `testprog steps` as
`-await-timeout` and forward it to spawned helpers. Each gate gets its
own allowance because it can span multiple operations. A removed
marker directory ends the helper wait so a missed cleanup signal cannot
strand it. Keep the allowance out of the command environment and the
argument inspection mode. On expiry the helper leaves a diagnostic
beside the gate for cleanup to check. Otherwise a child that timed out
during a grace period could be mistaken for one the runner killed.

Report expiry in test output with operation, allowance, elapsed time,
limiting parent where applicable, relevant identifiers, attempts and
last observation or error as available. Keep the last 16 KiB of agent
stderr and mark truncation. Collect no extra requests or output history
for diagnosis. The external controller owns recovery across guest loss.

**Results of disruptive cases.** The controller records the result and
the evidence for it outside the guest. Only a pass satisfies the case.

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

**Guest non-return (M7.10).** Judge the external controller separately
from the unavailable process. Require independent confirmation that the
assigned guest stopped, no observed return through the recovery deadline,
bounded expiry and a complete, readable host journal. Only then can the
controller case pass. Record the process outcome as unverified and REL-2
as inconclusive. An unexpected return, uncertain assignment or missing
evidence prevents a pass. This case establishes neither a hard hang nor
the durability of data on the guest.

Run the host case `TestUbuntuNonReturn` with `-force-stop-instance NAME`,
`-reboot-bundle DIR` and `-reboot-evidence FILE`. Reject partial or mixed
selections before guest access. Use the exclusively assigned disposable
Ubuntu guest and the preparation and trust checks of
[ADR 0047](0047-disruptive-reboot-controller.md).
After verifying the running workload and recording intent
on the host, issue `limactl stop --force NAME` once. This can lose guest
data. Never repeat an uncertain stop or start the guest during the
observation window. The stop command's exit status alone cannot confirm
the outage.

Observe the assigned instance through Lima independently of the stop
command. Require repeated observations of `Stopped` and continue checking
on the reboot controller's bounded retry schedule through the recovery
deadline. Record every attempt and error on the host. Require at least
two observations of `Stopped`. If Lima reports `Broken` or a temporary
management failure prevents an observation, retry within the same budget
while assignment remains certain. A later `Stopped` clears the gap.
If the deadline expires with only one confirmation or an unresolved gap,
the controller result is inconclusive.

`Stopping` is transitional. Lost connectivity alone cannot confirm a
stop. Once the guest has been observed stopped, a return to `Running`
prevents a pass even if it stops again. Stop guest operations immediately
on loss of assignment. A brief return between observations can escape
detection.

Use the existing `-recovery-timeout` setting (default 5m). Run the
Ubuntu experiment with `-recovery-timeout=30s` to exercise repeated
observations and the backoff ceiling. Start one monotonic deadline
immediately before recording stop intent. The stop request, observations
and pauses share that budget. Confirming the stop never resets the clock.
Earlier cancellation or expiry of a shorter parent deadline cannot count
as observing the full window.

Finalize the controller verdict and close the host journal while the
guest is still offline. Record which resources may remain. The case
must be able to finish even if restoration is impossible.

Restore the guest separately after checking the journal and confirming
the assignment. Start the assigned guest, authenticate it against the
original SSH key and verify the persistent run marker before removing
this run's credentials and temporary directory. Leave unrelated runs
untouched. Return the VM to its original state. Report any restoration
failure and remaining resources separately without revising the verdict.

**Required check (M10.3a, QA-1, OPS-2).** Give branch protection and
release publication one result named `check`. List each required job
as a direct dependency, including assembly and qualification. A skipped
job can satisfy branch protection, so run the gate even after a failure
and accept only successful results. Include the shipped-code scan
from [ADR 0024](0024-dependencies-and-cgo.md). The wider scheduled and
manual scans run independently.

Cancel superseded builds of a pull request. Queue the complete main
workflow because each push supplies a release candidate and overlapping
builds compete for the same runners. GitHub allows up to 100 waiting
runs. Queue order follows arrival at the concurrency group and can
differ from commit order.

**Developer commands (QA-1, PLAT-2).** Keep a single Makefile at the
repository root. Share the Go formatting and release tooling checks
with Linux CI. Keep the mixed-platform jobs independent of Make so
Windows needs no extra tooling and each project retains its own result.

Check Python projects separately because test modules can share a
name. Serialize their commands because uv manages one environment
for the workspace. Keep release assembly outside ordinary development
checks because it requires the files of a clean commit.

**Where it runs.**
- On every change, hosted CI runs the suite on Ubuntu 24.04 (x86-64 and
  ARM64) and on Windows, and cross-builds every target.
- On macOS, hosted CI builds and vets the target and does not run the
  suite. Hosted macOS machines are at times unavailable for longer than a
  job may wait for one; the job is then cancelled and the run counts as
  failed, which says nothing about the change and hides the runs that fail
  for a reason. macOS is best effort (PLAT-2) and the agent is developed on
  it, so the suite runs there on a developer's machine.
- Developers run the same command locally.
- Hosted Windows runners provide Windows Server. Windows 10 itself is first
  exercised in stage 2, on virtual machines (M7).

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
- Nothing beyond the Go toolchain is needed to build and test.
- `listen.json` serves anything that starts an agent on port 0. It can be left
  behind when an agent is killed. Check for a fresh publication before connecting.
- Behavior that differs between Windows Server and Windows 10 can go unnoticed
  until stage 2. The Windows spikes in the plan should therefore run on
  Windows 10.
- A problem that shows only on a clean macOS machine is found after the
  change is merged, not before. Until then macOS is covered by developers,
  who run the suite there, and by the cross-build, which builds and vets
  every change for macOS. The gate for a milestone stays Linux and Windows
  (PLAT-1, PLAT-2).
- Restarting an agent exercises REL-4. Verifying REL-2 across a real
  reboot requires a test observer that survives the reboot.
