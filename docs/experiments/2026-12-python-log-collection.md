# Python log collection over loopback HTTPS

The [hosted run](https://github.com/bhilton/remote-agent/actions/runs/52535375600)
on 2026-12-29 UTC tested the installed wheel at `10fd0f5` (Q87.5.2.1,
LOG-2 to LOG-4, [ADR 0054](../adr/0054-python-client.md)). The
[measurement workflow and consumer](https://github.com/bhilton/remote-agent/commit/abb996a50194fedfd2c7425f2bc45ff35d6bec80)
ran separately from normal CI.

## Backlog throughput

The consumer read each backlog once to verify SHA-256 per path. It then
timed three reads from opening the request through normal exhaustion,
counting payload bytes without saving them. Rates below are medians in
MiB/s. The last workload divides 8 MiB evenly among 256 files matched
by one pattern, so discovery and cursor generation cover the full set.

| Runner | Python | 8 MiB | 128 MiB | 256 × 32 KiB |
|---|---|---:|---:|---:|
| ubuntu-24.04 | 3.14 | 396.44 | 562.14 | 232.98 |
| ubuntu-24.04-arm | 3.15 | 612.96 | 770.70 | 330.14 |
| windows-2022 | 3.14 | 523.00 | 623.32 | 111.20 |
| windows-latest | 3.15 | 348.61 | 494.73 | 99.08 |

These warm loopback results include agent reads, TLS and client decoding.
Network transit and durable storage of evidence can limit throughput in
deployment. The measurements cover finite drains only. For
[final collection](../../python/README.md#finish-log-collection),
resume from the last committed cursor and read to normal exhaustion.
Check [known gaps](../../python/README.md#account-for-known-gaps)
even if a later pass succeeds.

## Peak allocations and CI cost

A separate read of each backlog measured peak Python allocations in
bytes with `tracemalloc`. This excludes native buffers and agent memory.
Increasing one file's size sixteenfold changed the peak by less than
500 bytes on each runner. The consumer releases batches as it goes.
Retaining all batches would make memory grow with the backlog.

| Runner | 8 MiB | 128 MiB | 256 × 32 KiB | Added case (ms) |
|---|---:|---:|---:|---:|
| ubuntu-24.04 | 2369672 | 2370140 | 2398434 | 24.543 |
| ubuntu-24.04-arm | 2369731 | 2369971 | 2396035 | 22.123 |
| windows-2022 | 2369977 | 2370047 | 2403610 | 43.478 |
| windows-latest | 2369751 | 2369535 | 2406332 | 36.288 |

The last column is the median of ten executions of the new acceptance
case in fresh directories. It includes fixture writes, baselines,
rotation, early close, resume, truncation and cursor rejection. The
case runs once per file consumer invocation. The timing excludes
shared setup such as building the wheel and starting the agent.
