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

## Alternatives considered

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
