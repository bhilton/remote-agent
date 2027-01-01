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

### Stops during cleanup (Q103)

Cgroup release can follow command completion (PROC-2, PROC-5, PROC-6,
PROC-11, QA-1, ADR 0052). Keep the first finished snapshot and the controller's
deadline decision. Reconcile cleanup within its existing budget,
independent of evidence collection. Expose `observed_stop` separately
on both remote results and reference phases. Keep the stop on the
original snapshot or the first one seen on a matching, timely cleanup
read. A pending read can be the only one to reveal it. A later failure,
timeout or stop-free reply cannot erase it.

The [stop race](../experiments/2027-01-stop-exit.md) shows why one
success rule cannot serve both purposes. The event example evaluates
completed work. A recorded request can have no effect on a natural exit
(ADR 0031). An otherwise passing ordinary exit remains successful. A
stopped outcome or expired controller deadline still prevents success.
The [reference driver](0057-workload-reference.md) rejects an observed
stop because a successful preparation authorizes a new command.

An additional GET cannot exclude a stop still in flight. A framework
that must prevent a subsequent phase on local cancellation has to
coordinate that decision with admission before issuing the stop.

### Live evidence (Q87.5a.2b.1)

Give [live collection and final drain](../workload-events.md#live-evidence-collection)
one writer (LOG-2 to LOG-4, QA-1, ADRs 0033 and 0054). Follow the exact
path before it exists. Require acceptance within the setup budget.
Acceptance cannot guarantee file access or completion of the first poll.

Readers hand complete batches to the writer. Advance the cursor only
after saving and flushing the corresponding bytes. Commit cursor updates
even when a batch carries no data. Keep the offset, partial line and validation
state across responses within one controller lifetime. File numbers are
local to a response, so match the path and committed offset again.
Require fresh confirmation of the file in the final drain even when
no new bytes arrive.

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
The collector is internal to the example.

### Framework callbacks (Q87.5a.2b.2)

When [callbacks](../workload-events.md#framework-callbacks) are enabled,
open the follow before submission. Offer validated events only after
saving their batch. One worker delivers them in order from a bounded
queue. Overflow or failure ends delivery independently of supervision
and evidence collection. Preserve the last successful sequence and
never retry a callback because its side effects may already have happened.

Finish collecting evidence before joining the worker. The framework
owns its callbacks and bounds their work. A timeout on the join would
allow code to use the caller's client after return. Running callbacks
inline would let a slow consumer delay control or collection. The
tradeoff is that a stuck callback can prevent return indefinitely.

The harness checks the attempt, live phase and unexpired supervision
window when claiming its one pending marker. Close that window on
completion, loss of control or expiry, before reconciliation or final
collection. A write already claimed may still take effect (ADR 0056).

### Qualifying live recovery (Q87.6b)

Final collection can conceal a failed live reconnect. The
[qualification cases](../workload-events.md#qualification-against-a-real-agent)
require a live measurement after each disruption. Keep one observer and
decoder across the reconnect and final drain. Drop the connection only
after the observer commits part of a record to test that boundary.

For agent replacement, require an acknowledged submission and live
progress before stopping the agent. Only live delivery of the measurement
written during downtime can authorize the helper to finish. Check the
serving instance, boot and original process, then recheck the live
window before release. Keep the original execution deadline.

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
