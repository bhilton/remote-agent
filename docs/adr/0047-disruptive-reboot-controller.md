# 0047. Observe a full reboot from the acceptance host

- **Status:** accepted
- **Date:** 2026-12-15

## Context

A guest cannot report its own disappearance. The observer in
[ADR 0022](0022-acceptance-harness.md) needs to decide whether REL-2 held
and check boot identity without spending a second reboot on the same
observations (QA-1, PLAT-1).

## Decision

Use a host-side Go acceptance test outside the ordinary guest bundle.
Keep the case independent of Go test reporting. Return the result,
findings and evidence location to the caller. Only a pass satisfies a
real case. M7.4 tests the controller with a scripted HTTPS target and
independent scripted environmental observations. Mark evidence as
simulated. A test passes when the decision matches the expected result,
including for a deliberately incorrect response.

Use the public Go client with mutual TLS and validate responses against
the matching OpenAPI document. Bound response reads and diagnostics.

### Before disruption

Require the environment to guarantee the assignment for the actual
connections and requests, including retries (Q79, ADR 0008). An address,
CA match or boot ID alone cannot establish this. Observe the agent,
submit a controlled workload once with a request ID and establish that
the process is running. Require a newly created process and matching
process and request IDs throughout. If the start returns `accepted`,
observe by ID within the process allowance until running. Never
resubmit or follow redirects.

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

Apply ADR 0022's four results. A confirmed violation fails. Known
environmental obstacles such as rejection, reassignment or broken
provisioning are infrastructure errors. A local certificate verification
failure identifies a trust problem. A remote TLS alert alone can leave
the cause unknown. Stop in both cases and report an unexplained alert
as inconclusive. The same applies to uncertain continuity, unconfirmed
disruption and unexplained missing evidence.
A documented 404 for a missing record or an unexplained 500 alone cannot
establish a defect. Local capture is best effort (ADR 0004).

### Rehearse preparation on an assigned Ubuntu guest (M7.7)

Use an opt-in host case, `TestRebootRehearsal`, outside the portable
bundle. Require all three flags `-rehearsal-instance`,
`-rehearsal-bundle` (extracted directory) and `-rehearsal-evidence`
(new private host file outside the checkout). Skip when none is
supplied. Ordinary CI uses controlled substitutes. This case cannot request a disruption.

Require a trusted bundle from the same clean revision as the host
checkout. Check the OpenAPI bytes, both executable package paths,
Linux ARM64 build settings and clean embedded Git revisions before
guest access. Copy only the two programs and necessary configuration
and credentials into a fresh private guest directory. Verify the
program digests after delivery. This checks consistency under a trusted
build, not the origin of untrusted inputs.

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
system service with `Type=exec`, `Restart=no` and `KillMode=process`
(ADR 0040). Give it persistent state and `127.0.0.1:0`. Match the active
unit's main PID to the documented listen file and its start time to the
authenticated agent description. Require Linux ARM64 outside developer
mode. Record the independent kernel identity separately. Reject agent
replacement through the final probe by rechecking the main PID and
unit invocation ID. This establishes which agent accepted the work
without choosing a production launcher.

Share the reboot controller's validated initial observation and single
submission path. The agent launches the bounded helper. After observing
the new process running, independently verify the unique listener over
SSH, release its gate through SSH and wait without output for the same
process and request to finish with outcome `exited` and the expected
exit code. Record real rehearsal evidence incrementally on the host,
including the revision, digests, assignment, identities, probe, outcome
and cleanup. Never report a reboot or a REL-2 pass from this case.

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

Keep the rehearsal incapable of disruption. Use a separate host test,
`TestUbuntuReboot`, with `-force-restart-instance NAME`, `-reboot-bundle DIR`
and `-reboot-evidence FILE`. Apply the rehearsal's bundle, journal,
assignment and service checks. Skip without these flags. Reject partial
or mixed opt-ins before either case touches a guest. Never infer a target.

Before the first launch, create a fresh random marker and sync the two
programs, configuration, guest credentials, marker, run directory and
its parent by name. Losing setup would obscure the result. Leave agent
records to the agent's own durability policy. After submission, check
the helper listener and original unit immediately before recording
intent. Require enough of the helper lifetime (default 10m) left to
cover recovery. Issue one `limactl restart --force NAME` on the host.
Observe its completion separately from independent recovery. Give the
command the same recovery deadline, reap it and serialize journal writes.
A lost reply still requires independent observation. A certificate pin
mismatch is a local verification failure.

Rediscover the SSH port under the original assignment and pinned key.
Only read the marker and kernel boot UUID until the marker matches and
a valid different kernel UUID is observed. Retire the original tunnel.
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

Run `TestUbuntuGracefulReboot` with `-graceful-reboot-instance NAME`,
`-reboot-bundle DIR` and `-reboot-evidence FILE`. Reject partial or mixed
selections before guest access. Use the real agent and the same
preparation, assignment, evidence, recovery and cleanup rules as M7.8.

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

## Independent recovery qualification (Q99.4b.2a)

Use a separate opt-in host case outside the portable suite. The
[storage probe](../experiments/2026-12-recovery-roots.md) supports two
prepared plain VZ ARM64 guests, Ubuntu 24.04 normal and Ubuntu 26.04
recovery. The operator assigns both stopped guests and one exclusive
cache disk, with formatting disabled. Pin both SSH identities before
boot. Require an unused disk and both guests stopped before every start.
Record intent before each action. Bound the sequence and never repeat
an ambiguous action, unlock a disk or continue after a trust failure.
Leave uncertain resources for independent inspection.

Record the assignments, boot and storage observations, service and
process identities, outcomes and execution counts outside both guests.
Check each root, the cache UUID and a fresh run marker across handoffs.
A guest's identity can establish only its own assignment. This case
cannot establish continuity of one physical target or firmware fallback.

Exercise [independent state](0053-serving-instance-identity.md) with a
missing normal request after a completed helper. Verify refusal in
normal, stale submission refusal and byte-exact evidence in recovery,
and a separately authorized rescue command. On return require normal
to remain blocked until exact repair and restart. Read the original
outcome without resubmission, execute fresh work and confirm retained
rescue history. Use external execution markers. Script negative
observations in ordinary CI. Actual boots require explicit opt-in.

### Guest storage faults (Q99.4b.2b.2b.1)

Use a separate opt-in case for the [Ubuntu persistent storage
profile](../configuration.md#ubuntu-with-persistent-state). Require both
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
