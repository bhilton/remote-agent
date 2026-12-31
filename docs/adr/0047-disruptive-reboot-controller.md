# 0047. Observe a full reboot from the acceptance host

- **Status:** accepted
- **Date:** 2026-12-15

## Context

A guest cannot report its own disappearance. The observer in
[ADR 0022](0022-acceptance-harness.md) needs to decide whether REL-2 held
and check boot identity without spending a second reboot on the same
observations (QA-1, PLAT-1).

## Decision

Keep disruptive Go cases on the host outside the portable suite.
Return the verdict, findings and evidence path independently of Go
test reporting. Only a pass satisfies a real case. In ordinary CI
compare the controller's decisions with expected findings for scripted
HTTPS and environmental observations, including deliberate violations
(M7.4). Mark that evidence simulated.

Use the public Go client with mutual TLS, matching OpenAPI validation
and bounded reads and diagnostics. Require explicit, separate opt-ins
for real guest cases. Skip without selection and reject partial or mixed
selections before guest access. Never infer a target.

### Before disruption

Require the environment to guarantee the assignment for the actual
connections and requests, including retries (Q79, ADR 0008). An address,
CA match or boot ID alone cannot establish this.

Inspect the initial agent. For new work require the expected development
build, a complete request index, available cgroup containment and cleanup
readiness. Bind the controlled request to that inspected `instance_id`
([ADR 0053](0053-serving-instance-identity.md)). Submit once with a request
ID. Require creation and matching request and process IDs throughout.
If initially `accepted`, observe by process ID within the process allowance
until running. Never resubmit or follow redirects. A degraded replacement
can still report earlier work, so leave recovery reads independent of
readiness for new commands.

Create a new JSON Lines file on the controller for each run. Append
observations as they arrive. Before requesting disruption, record the
case, revision, assignment, initial boot ID, request and process IDs,
observed running state, expectations and action intent. If an essential
write fails, do not request disruption. Check every write and close.
Write directly without application buffering or forced synchronization.
The requirement covers guest loss. Simultaneous controller power loss
can lose buffered writes.

### Disruption and recovery

Start one monotonic deadline immediately before requesting disruption.
The host's `-recovery-timeout` defaults to 5m. Agent observations use
`-request-timeout` (10s by default). Both accept positive durations up
to 24h. The action, confirmation, continuity checks, recovery requests
and pauses share the remaining time. Respect cancellation and earlier
parent deadlines. Progress never restarts the allowance.

Request one full reboot. Record acknowledgement, rejection or uncertainty.
A lost reply may follow a successful action, so never repeat the request.
Even after an ambiguous reply, seek independent confirmation that the
assigned target entered a new kernel session. Neither agent behavior nor
lost connectivity can confirm this. Fast startup can preserve a session.
Only after confirmation and assurance of continuing assignment may the
controller contact the agent again. Stop if that assurance is lost.

Observe the agent and look up the original process without output.
Retry only the interrupted read on refusal, reset, abort, timeout,
temporary DNS failure, unreachable host or network, or premature transport
disconnect. Do not retry verification failures, malformed replies,
HTTP errors or evidence errors. Try immediately, then vary pauses slightly
at random to spread concurrent recoveries. Nominal pauses double from
1s through 2s, 4s and 8s to a maximum of 10s including variation.

Append times, independent evidence, connectivity changes, errors,
attempt counts and elapsed time as available. Record separate findings
and the result even at expiry. Report evidence errors to the caller
if the file cannot record them.

### Judging the case

After a confirmed full reboot on the same target, require the original
process to be finished with a completion time. Preserve a recorded final
outcome (ADR 0003). For work left without a final outcome, require
`interrupted` with no exit code and an explanation. Evaluate boot identity
for every outcome. Evaluate the interruption reason only for interrupted
processes (ADRs 0023 and 0029).

| Boot IDs at acceptance and settlement | Expected reason if interrupted | Identity finding |
|---|---|---|
| Both nonempty and different | `reboot` | Changed |
| Both nonempty and equal | `runner_lost` | Contract violation |
| Either explicitly empty | `runner_lost` | Change unverified, fallback allowed |

The controlled environment must establish that the observed agent
instances represent acceptance and settlement. An extra restart can
change ID availability after the outcome was written. If this association
is uncertain, mark the reason unverified and the case inconclusive
unless a violation is established independently. Still check the
process outcome and the observed boot IDs.

A missing or null required field violates the schema. An explicitly
empty ID permits a pass when the fallback and other checks hold.
Keep established violations even if later observations are unavailable.

Test preservation separately through the public API (Q88). Observe
completed commands with exit codes 0, 5 and 143 before a simulated boot
change and require the same outcomes and codes afterwards. Also verify
interruption of unfinished work whose runner is gone. Reading the
runner's private record format would couple the suite to agent internals.

Apply [ADR 0022's four verdicts](0022-acceptance-harness.md#results-of-disruptive-cases).
Confirmed violations fail. Rejection, reassignment, broken provisioning
and local certificate or pin verification failures are infrastructure
errors. Stop on trust failures. An unexplained remote TLS alert leaves
the cause uncertain and the result inconclusive, as do uncertain
continuity, unconfirmed disruption or unexplained gaps in evidence.
A documented 404 for missing history or unexplained 500 alone cannot
establish a defect. Local capture is best effort (ADR 0004).

### Rehearse preparation on an assigned Ubuntu guest (M7.7)

The [TestRebootRehearsal invocation](../experiments/2026-12-ubuntu-rehearsal.md#repeat)
requires the assigned instance, extracted bundle and a new private
host journal outside the checkout. It cannot request disruption.

Require a trusted bundle from the same clean revision as the host
checkout. Check the OpenAPI bytes, both executable package paths,
Linux ARM64 build settings and clean embedded Git revisions before
guest access. Copy only the two programs and necessary configuration
and credentials into a fresh private guest directory. Verify the
program digests after delivery. These checks assume a trusted
build and cannot authenticate untrusted inputs.

Use the exclusively assigned disposable Lima guest and share the
[experiment's](../experiments/2026-12-ubuntu-reboot.md) concrete SSH
controls in `acceptance/limavm`. Check assignment and the original SSH
key throughout. Give each run separate temporary agent and client CAs.
Keep the CA keys and controller key on the host. Forward a private host
Unix socket over authenticated SSH to the guest loopback listener.
Use the public client's mutual TLS checks and also verify the exact
provisioned leaf certificate on every connection before HTTP. A different
certificate from the same CA must receive no request. Do not rotate keys
during a run or fall back to TCP if forwarding fails.

Start the agent once as the ordinary user under a unique transient
system service with `Type=exec`, `Restart=no`, `Delegate=yes` and
`KillMode=process` (ADR 0040). Delegation lets the agent create command
cgroups. Give it persistent state and `127.0.0.1:0`. Verify delegation
and match the active unit's main PID to the listen file. Match the
file's start time to the authenticated agent description. Require Linux
ARM64 outside developer mode. Record the independent kernel identity
separately. Reject agent replacement through the final probe by
rechecking the main PID and unit invocation ID. This establishes which
agent accepted the work without choosing a production launcher.

Use the single submission path above. Once the bounded helper is running,
verify its unique listener independently over SSH. Release the gate by
SSH and wait without output for the same process and request to finish
with `exited` and code 6. Journal the digests, identities, probe, outcome
and cleanup alongside the initial evidence. Rehearsal establishes
neither reboot nor REL-2.

Bound setup, observations and cleanup (ADR 0022). If submission is
ambiguous, never resubmit. Attempt gate release even without a process
ID while management trust holds. Record the unique directory and unit
before creation. Arm cleanup before launch or submission can lose its
reply. Keep state while any runner may still use it. On HTTPS
identity loss stop API use.
On SSH assignment uncertainty stop all guest operations, including
cleanup. Close local resources regardless. Stop only this run's service
and remove credentials when safe. Remove successful runs' files, retain
failed-run diagnostics and report remaining resources. Preserve an
established failure through cleanup. Incomplete cleanup precludes a pass.

### Force one restart of an assigned Ubuntu guest (M7.8)

The [TestUbuntuReboot invocation](../experiments/2026-12-ubuntu-rel2.md#repeat)
selects the guest with `-force-restart-instance`. Apply the rehearsal's
bundle, journal, assignment and service checks.

Before the first launch, create a fresh random marker and sync the two
programs, configuration, guest credentials, marker, run directory and
its parent by name. Losing setup would obscure the result. Leave agent
records to the agent's own durability policy. After submission, retire
the original tunnel. Check the helper listener and original unit just
before recording intent. The remaining helper lifetime (default 10m
in total) must cover recovery. Issue one `limactl restart --force NAME` on the host.
Observe its completion separately from independent recovery. Give the
command the same recovery deadline, reap it and serialize journal writes.
A lost reply still requires independent observation.

Rediscover the SSH port under the original assignment and pinned key.
Only read the marker and kernel boot UUID until the marker matches and
a valid different kernel UUID is observed.
Check the original provisioning and move any stale listen file aside
before starting a distinct transient unit once with the same state and
configuration. The agent can settle work before serving. After an
ambiguous launch, use read-only discovery of that unit. Never move the
listener again or launch another agent.
Bind the fresh listen file to the active unit and authenticated agent
as in the rehearsal. Use a fresh socket and client with the original
certificate pin. PIDs, ports and timestamps can repeat across boots.
Verify unit continuity through the lookup and apply the findings above.
Require interruption for the gated workload in this forced restart case.

Use rehearsal cleanup until disruption is possible, including a definite
failure to issue the command. From then on never release the old gate or
stop the original unit. Only clean verified recovery resources after
independent confirmation. Close host resources even on loss of assignment.
Record remaining resources, preserve failed or uncertain runs' diagnostics
and remove credentials when safe. Incomplete cleanup prevents a pass.

### Measure orderly shutdown on Ubuntu (M7.9, Q72)

The [TestUbuntuGracefulReboot invocation](../experiments/2026-12-ubuntu-graceful.md#repeat)
selects the guest with `-graceful-reboot-instance`. Apply M7.8 preparation,
assignment, evidence, recovery and cleanup rules.

Keep the workload gated. Accept `interrupted` under the rules above
or `exited` with code 143 or 137 and no interruption reason. These
codes are consistent with SIGTERM and SIGKILL respectively. Neither
proves what caused the exit. Only this orderly reboot test restricts
the recorded exit to those codes. Reject other outcomes and codes,
including 0 and the helper's normal exit of 6, because the host never
releases the gate. Require independent shutdown, guest continuity and
boot identity checks for both accepted outcomes.

Preserve the observed exit code and any explanation even on failure.
For a recorded exit, mark the interruption reason `not_applicable`.
Require the same assurance of agent continuity as for interruption.
Report measurement completeness and the acceptance verdict separately
in the host journal and Go test output. Only a complete measurement with
a passing verdict and successful cleanup passes the test.

Before disruption read current-boot entries directly from persistent
journal storage. A default query can also return volatile entries.
Leave guest logging configuration alone. In the same SSH operation as
the final listener and unit probe, check that `multi-user.target` is
still active after the probe and then sample guest `CLOCK_MONOTONIC`.
Record the sample and boot ID on the host before requesting reboot.
Abort on missing prerequisites. A known setup failure is an infrastructure
error.

Request `sudo -n systemctl reboot` once over pinned SSH. A lost reply
leaves the request uncertain. Never retry or fall back to a forced restart.
Confirm continuity and a changed kernel session as in M7.8. On the same
guest, require a structured PID 1 journal entry from the original boot
showing a successful stop of `multi-user.target` after the probe.
Match the original `_BOOT_ID` and require `__MONOTONIC_TIMESTAMP`
strictly later than the sample in microseconds. This compares journal
receipt with the probe on one clock within one boot.
This establishes entry into the shutdown sequence. It cannot prove that
every shutdown step completed. Collect the original agent unit's events
for diagnosis when available.

If shutdown evidence is missing, the orderly shutdown measurement is
inconclusive. Still recover and observe the original process when kernel
change and assignment are confirmed. Preserve independent violations.
Prioritize the process lookup over journal reads within the shared
recovery allowance. Record both findings before cleanup decides which
diagnostics to retain.

### Independent recovery qualification (Q99.4b.2a)

The [two-guest qualification](../recovery-qualification.md) uses the
[storage probe's](../experiments/2026-12-recovery-roots.md) plain VZ ARM64
guests with independent Ubuntu 24.04 normal and 26.04 recovery roots.
Pin both SSH identities before boot. Require both assigned guests stopped
and the exclusive cache disk unused before each start. Disable formatting.
Journal intent before each action and bound the whole sequence. Never
repeat an ambiguous action, unlock a disk or continue after trust loss.
Leave uncertain resources for independent inspection.

Record the assignments, boot and storage observations, service and
process identities, outcomes and execution counts outside both guests.
Check each root, the cache UUID and a fresh run marker across handoffs.
A guest's identity can establish only its own assignment. This case
cannot establish continuity of one physical target or firmware fallback.

Withhold the request of a completed normal helper. The two refusals
exercise different guarantees of [ADR 0053](0053-serving-instance-identity.md).

- Degraded normal must reject a fresh request bound to its current
  instance with 503 `request_index_incomplete`, including after return
  until exact repair and restart.
- Recovery has independent state. It must reject the unchanged normal
  submission with 409 `agent_instance_changed`. Verify byte-exact normal
  output and log evidence and run a separately authorized rescue command.

After repair read the original outcome without resubmission, execute
fresh work and confirm retained rescue history. Check independent
execution markers for duplicates. Script negative observations in CI.

#### Guest storage faults (Q99.4b.2b.2b.1)

Use a [separate opt-in](../recovery-qualification.md#storage-faults)
for the [Ubuntu persistent storage
profile](../operations.md#ubuntu-with-persistent-state). Require both
assigned guests and two distinct exclusive disks with formatting disabled.
Keep both disks attached. Never infer permission to change mount
configuration from a healthy recovery invocation.

For each guest establish a completed command, then exercise a missing
mount declaration, a populated substitute volume and a read-only cache.
Use a fixture-owned baseline for the mount table configuration. Check
the exact expected file before every change. Leave the configuration
untouched on drift. Require fresh boot and fault evidence, a settled
dependency or condition refusal, no agent execution or restart and
unchanged state. An unavailable listener alone proves none of these.

Record the observation on the host before restoring the declared
configuration. Stop on uncertain actions or lost trust. After each
restoration require automatic service startup, the original result and
output by process ID, a single execution and successful fresh work.
Keep Python interface checks independent of Lima. The controller can
observe an unavailable service and inspect a returning instance but
cannot diagnose a mount through an absent listener.

## Alternatives considered

- A reboot acknowledgement only establishes that a request was accepted.
  Stopping the agent unit alone can happen during a service restart.
  Requiring the last shutdown messages risks depending on writes after
  the journal has stopped recording.

- A switch on the rehearsal could turn its ordinary invocation into a
  disruptive one. Naming the instance in the action flag keeps them separate.
- Syncing agent state from the test would change the behavior under test.
- Automatic service restart could settle work before independent checks
  establish which agent wrote the outcome.

- An agent description alone leaves submission and independently
  observed liveness untested. A rejected reboot is a setup failure
  and cannot represent a successful rehearsal.
- A host TCP forward requires port allocation. A private socket avoids
  that race. Direct routing would constrain the guest network.
- A permanent unit would couple the case to installation work. A
  foreground SSH command ties agent survival to its connection.
- Another controller or separate SSH implementation would duplicate
  target checks. A general VM interface has only one user environment.
- A standalone executable needs packaging and invocation conventions.
  The Go suite already has the client, schema validation and test runner.
  The Python example exercises a separate consumer (ADR 0045).
- Concurrent probes can observe the original session and add traffic
  during shutdown. Independent phase budgets can extend an outage.
- Rewriting a summary risks losing earlier evidence. A second result
  file would need to agree with the journal.

## Consequences

A real run still needs an assignment guarantee, independent event
evidence and a workload known to be running at disruption. Choose the
controls and delivery mechanism with that environment. Scripted cases
cannot establish actual reboot behavior or platform coverage.
