# 0044. Measure the cost of the agent on one machine

- **Status:** accepted
- **Date:** 2026-12-13

## Context
PERF-1 asks how much the agent interferes with tests. Storage, process
creation and file scanning depend on the machine. A hosted Windows Server
result cannot tell us what starting a command costs on Windows 10 (Q75).

## Decision
Use the [single-host experiment](../experiments/2026-12-perf.md) to
measure the shipped build over loopback.
Use developer mode throughout the baseline and repeat transfers under
mutual TLS on the same machine. Check reuse to keep connection setup
out of transfers. Measure fresh TLS requests separately, including the
client handshake interval, and time the agent credential parsers on
their own. Record agent CPU over whole batches because individual
operations can be shorter than a counter tick. Measure both
what a controller waits for and the resources used on the machine. Keep
the same workloads for hosted and representative runs. Set targets only
after reviewing results from representative Ubuntu 24.04 machines on
x86-64 and ARM64 and Windows 10 on x86-64 with the owner.

## Alternatives considered
- Hosted thresholds would tie the contract to a particular set of virtual
  machines. Their results are provisional baselines. macOS runs provide
  development evidence only.
- Timing a start without waiting would miss the cost of learning the
  outcome. Timing only the complete request could blame a slow response
  on process creation. Record both startup and end-to-end time (ADR 0043).

## Consequences
A slow result is evidence. Only an invalid run fails the experiment.
M4 stays open pending representative measurements and targets. A start
taking a large part of a second on Windows 10 calls for reconsidering Q75.
Every command remains tracked (ADR 0009).

The [hosted TLS comparison](../experiments/2026-12-perf.md#hosted-mutual-tls-comparison-2026-12-14-utc)
completed the M5 requirement for valid results on all three jobs. The
fixed mode order and single ECDSA P-256 profile limit comparisons.
Repeat the TLS workloads on representative machines before setting targets.
