# 0055. Evaluate one workload independently of the agent

- **Status:** accepted
- **Date:** 2026-12-29

## Context

The controller example checks the transport contract. A test framework
also needs to reconcile process outcome, application events and collected
artifacts (PROC-2, LOG-2 to LOG-4, FILE-1, FILE-5, QA-1). A successful
exit alone cannot prove a test passed.

## Decision

Use a standalone Go executor and a typed Python consumer in
[examples/workload](../../examples/workload/README.md). Keep the fixed
operations and [event format](../workload-events.md) in the example.
Run locally without credentials. Test the same fixtures in both languages
and evaluate actual executor output. Build the executor separately from
the wheel. Keep observation and retry decisions with the framework
([ADR 0054](0054-python-client.md#asynchronous-supervision)).

Generate and verify deterministic bytes. Pace generation so progress can
be observed during execution. Use cooperative local deadlines. A blocked
file operation can outlast a deadline. Keep overall supervision independent
on the controller. Report the process result, workload verdict and evidence
completeness separately. Independently check the expected artifact before
declaring a pass.

### Remote execution (Q87.5a.2a)

Keep a synchronous remote entry point in the workload example. Accept a
caller-owned client and use only public wheel operations. Keep the local
path independent of that package. The controller owns deployment, its
execution deadline and reconciliation. These policies belong to the
framework because a lost submission can leave work running, and only
the controller knows the assignment and recovery policy (ADR 0054).

Preserve the request ID, process snapshot if known, deadline decision,
workload verdict and evidence completeness. A stop can produce exit zero
(ADR 0031). Never infer overall success from a workload verdict alone.
Use the [remote workflow](../workload-events.md#remote-execution) for
readiness, submission and bounded evidence collection. Reuse final
collection for both modes.

### Live evidence (Q87.5a.2b.1)

Use a single writer for the live stream and final drain (LOG-2 to LOG-4,
QA-1, ADRs 0033 and 0054). Follow the exact path before it exists.
Opening must succeed within the setup budget. It confirms acceptance
of the request. File access can still fail. A reader hands complete
batches to the writer. Only the writer can advance the cursor, after
saving the corresponding bytes. Keep the offset, partial line and
validation state across responses within one controller lifetime.
Process even empty cursor updates. Match the path and committed offset
again when a new response assigns its own file numbers. Require the
file to be found during the final drain even when no new bytes arrive.

Retry transient observation failures with bounded backoff. Never
resubmit a command or silently discard a checkpoint. Retire a reader
before cancellation and ignore its late results. A blocked open must
not prevent final collection under a separate deadline. Report a live
failure independently of whether the drain recovers the evidence.
Require a clean end to the drain. Detected loss, replacement, truncation
or conflicting offsets leave evidence incomplete.

Share event order checks with local evaluation. Keep the attempt ID and
sequence number on each validated record. The phase records where its
terminating newline arrived. Even a live record can be stale (ADR 0056).
Keep previously observed failures when later evidence is incomplete.
The collector is internal to the example. Callback delivery follows in
Q87.5a.2b.2.

## Alternatives considered

- Independent live and final downloads would require reconciling two
  histories and could repeat events at the handoff.

- Extending the generic controller example would mix workload-specific
  event and artifact rules into a demonstration of transport recovery.
- Relying on the agent timer alone would let a stalled target clock
  delay the controller's recovery decision.

- A scripted transport test would miss disagreements between the writer
  and the consumer about event boundaries, outcomes or artifact content.
- An SDK or an agent endpoint for these messages would bind other
  workloads to one framework's reporting policy.
- Trusting only the executor's checksum could accept consistently
  generated but incorrect content.

## Consequences

The local example (Q87.5a.1) can run in CI on each target without an
agent. Remote deployment and observation (Q87.5a.2) use the public client.
The format can evolve with the example. It adds no agent compatibility
obligation. A stream cursor alone cannot acknowledge framework callbacks.
