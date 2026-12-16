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
running process to be finished and interrupted with no exit code, a
completion time and an explanation. Evaluate the interruption reason
and boot identity separately (ADRs 0023 and 0029).

| Boot IDs at acceptance and settlement | Expected reason | Identity finding |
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

Apply ADR 0022's four results. A confirmed violation fails. Known
environmental obstacles such as rejection, reassignment or broken
provisioning are infrastructure errors. A local certificate verification
failure identifies a trust problem. A remote TLS alert alone can leave
the cause unknown. Stop in both cases and report an unexplained alert
as inconclusive. The same applies to uncertain continuity, unconfirmed
disruption and unexplained missing evidence.
A documented 404 for a missing record or an unexplained 500 alone cannot
establish a defect. Local capture is best effort (ADR 0004).

## Alternatives considered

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
