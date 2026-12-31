# Admission and cleanup readiness on Linux (Q51.4d.2)

On 2026-12-22 UTC, the median paired increase in start latency without
waiting was 0.170–0.205 ms for the Q51.4d.2 prototype with no background
work on this Ubuntu ARM64 VM. With 10,000 retained commands it was
0.17–0.19 ms. The agent discovers candidates at startup and rechecks
outstanding work on each readiness query and new admission. Completed
history had little effect on this check. Startup time was excluded.

Concurrency matters. With 100 healthy commands, each readiness query
added about 4.05–4.12 ms and a start without waiting added 4.72 ms.
Sequential throughput for short commands with a combined wait fell from 220 to
105 commands/s for the ordinary account and from 223 to 106 for root.
Even released helpers have ownership records to check. Caching a
positive answer across requests would miss intervening runner loss.
The measurements cover one controller on a VM. M4 still needs representative
hardware and workloads.

The candidate accepted all 9,600 measured healthy starts, including
sequential submissions without waiting for marker publication. With
abandoned work it refused all 1,600 measured submissions and reported
false on all 800 readiness queries. Median refusal time was under
0.19 ms. In the abandoned rows, throughput counts refusals for POST.

## Readiness

| Workload | Account | A median / p95 | B median / p95 | Paired Δ (ms) | A / B requests/s |
| --- | --- | ---: | ---: | ---: | ---: |
| Idle | Ordinary | 0.070 / 0.125 | 0.104 / 0.138 | +0.023 | 12,015.6 / 9,845.6 |
| Idle | Root | 0.070 / 0.130 | 0.081 / 0.155 | +0.010 | 11,175.3 / 10,299.4 |
| 1 running | Ordinary | 0.059 / 0.077 | 0.105 / 0.159 | +0.046 | 15,059.9 / 8,308.9 |
| 1 running | Root | 0.059 / 0.077 | 0.109 / 0.163 | +0.050 | 14,818.1 / 7,936.7 |
| 10 running | Ordinary | 0.064 / 0.084 | 0.482 / 0.628 | +0.419 | 14,045.7 / 1,941.4 |
| 10 running | Root | 0.064 / 0.091 | 0.472 / 0.630 | +0.406 | 13,329.0 / 1,984.7 |
| 100 running | Ordinary | 0.064 / 0.100 | 4.126 / 4.836 | +4.054 | 12,424.7 / 239.3 |
| 100 running | Root | 0.064 / 0.111 | 4.191 / 4.846 | +4.122 | 12,631.6 / 234.3 |
| 10 released | Ordinary | 0.064 / 0.101 | 0.324 / 0.484 | +0.256 | 12,918.2 / 2,859.4 |
| 10 released | Root | 0.062 / 0.093 | 0.329 / 0.487 | +0.265 | 13,830.1 / 2,944.2 |
| 10,000 retained | Ordinary | 0.105 / 0.139 | 0.113 / 0.145 | +0.009 | 8,780.0 / 8,184.9 |
| 10,000 retained | Root | 0.099 / 0.131 | 0.111 / 0.135 | +0.013 | 9,279.0 / 8,507.5 |
| 1 abandoned | Ordinary | — | 0.114 / 0.173 | — | — / 7,543.6 |
| 1 abandoned | Root | — | 0.115 / 0.181 | — | — / 7,718.6 |

## Start without waiting

Latency covers the POST alone. Each successful cycle also includes
the subsequent GET waiting for completion and client validation.

| Workload | Account | A median / p95 | B median / p95 | Paired Δ (ms) | A / B cycles/s |
| --- | --- | ---: | ---: | ---: | ---: |
| Idle | Ordinary | 0.759 / 1.448 | 0.920 / 1.294 | +0.170 | 238.8 / 232.5 |
| Idle | Root | 0.759 / 1.332 | 0.924 / 1.400 | +0.205 | 239.8 / 228.1 |
| 1 running | Ordinary | 0.870 / 1.404 | 1.144 / 1.796 | +0.294 | 235.3 / 207.7 |
| 1 running | Root | 0.845 / 1.366 | 1.078 / 1.564 | +0.222 | 228.8 / 214.1 |
| 10 running | Ordinary | 0.902 / 1.536 | 1.476 / 2.140 | +0.558 | 225.7 / 195.7 |
| 10 running | Root | 0.886 / 1.447 | 1.513 / 2.520 | +0.615 | 225.2 / 193.8 |
| 100 running | Ordinary | 0.996 / 1.516 | 5.752 / 6.582 | +4.715 | 213.0 / 104.8 |
| 100 running | Root | 1.009 / 1.915 | 5.759 / 6.628 | +4.721 | 213.1 / 104.9 |
| 10 released | Ordinary | 1.034 / 1.622 | 1.430 / 2.090 | +0.395 | 221.0 / 196.0 |
| 10 released | Root | 1.001 / 1.649 | 1.336 / 2.154 | +0.298 | 216.4 / 198.2 |
| 10,000 retained | Ordinary | 0.823 / 1.504 | 0.998 / 1.482 | +0.170 | 219.9 / 224.8 |
| 10,000 retained | Root | 0.768 / 1.500 | 0.976 / 1.379 | +0.186 | 244.3 / 239.8 |
| 1 abandoned | Ordinary | — | 0.184 / 0.221 | — | — / 5,129.7 |
| 1 abandoned | Root | — | 0.176 / 0.219 | — | — / 5,409.5 |

## Wait for completion in the start request

| Workload | Account | A median / p95 | B median / p95 | Paired Δ (ms) | A / B commands/s |
| --- | --- | ---: | ---: | ---: | ---: |
| Idle | Ordinary | 4.011 / 5.471 | 4.143 / 5.573 | +0.234 | 242.2 / 231.4 |
| Idle | Root | 4.195 / 6.136 | 4.082 / 5.366 | +0.134 | 229.1 / 237.4 |
| 1 running | Ordinary | 4.220 / 5.807 | 4.261 / 5.334 | +0.114 | 229.4 / 224.4 |
| 1 running | Root | 4.122 / 5.636 | 4.458 / 5.594 | +0.309 | 236.9 / 216.4 |
| 10 running | Ordinary | 4.225 / 5.550 | 4.727 / 5.829 | +0.522 | 229.8 / 204.5 |
| 10 running | Root | 4.276 / 5.114 | 4.977 / 6.740 | +0.534 | 229.2 / 191.9 |
| 100 running | Ordinary | 4.403 / 5.488 | 9.392 / 10.508 | +5.078 | 219.9 / 105.3 |
| 100 running | Root | 4.294 / 5.704 | 9.492 / 10.278 | +5.096 | 223.0 / 105.8 |
| 10 released | Ordinary | 4.068 / 5.061 | 4.529 / 5.922 | +0.466 | 233.6 / 213.6 |
| 10 released | Root | 4.251 / 5.803 | 4.540 / 5.850 | +0.271 | 223.6 / 213.8 |
| 10,000 retained | Ordinary | 4.113 / 5.338 | 4.133 / 5.089 | -0.037 | 236.9 / 234.4 |
| 10,000 retained | Root | 3.754 / 5.030 | 3.864 / 4.533 | +0.114 | 256.2 / 251.1 |
| 1 abandoned | Ordinary | — | 0.176 / 0.209 | — | — / 5,727.4 |
| 1 abandoned | Root | — | 0.180 / 0.220 | — | — / 5,325.9 |

## Method

Compare #115 at `d808205378f78d3da363ef3b9e3da80715418f08` (A) with
the Q51.4d.2 prototype (B). This report identifies only A by revision.
Repeating the comparison requires reconstructing the candidate and
temporary controller. Build both agents with Go 1.27.5 and
`CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o <output> ./cmd/remote-agent`.
Use the [ownership experiment](2026-12-linux-cgroup-ownership.md)
environment on Ubuntu 24.04 ARM64, kernel 6.8.0-147, systemd 255,
guest ext4 under `/var/tmp` with `commit=30`.

Run the Python 3.12 controller and agent together in a transient service
with `Delegate=yes`, first as an ordinary user and then as root. Select
cgroup containment and disable expiry. Verify the request index and
startup probe. Reuse a loopback mutual TLS connection per agent.
Time each request with a monotonic clock from sending the request through
reading the response body. Check status and decode outside the timer.

For each account run ABBA twice. Discard ten warmups and measure 100
sequential requests per operation per block. Report pooled median and
nearest-rank p95 in milliseconds (400 samples per build), median of the
four paired differences in block medians (B minus A) and median block
throughput. Pair adjacent A and B blocks in either order. Include client
validation between requests in throughput. For a start without waiting,
time the POST alone but include the subsequent GET waiting for completion
in the cycle rate. Check every accepted `/usr/bin/true` for HTTP 201 at
submission and a successful exit on completion.

Start each block with fresh state. Measure `GET /v1/agent`, then
`POST /v1/processes?wait=finished`, then plain `POST /v1/processes`
with a separate wait. Check the expected owner and group sets before
each series. Repeat with 1, 10 and 100 concurrent sleeping commands.
End those commands and repeat with ten helpers kept after ordinary
shell exit. Verify release markers, terminate helpers and restart
to collect their groups.

For B only, kill the runner of a sleep that ignores SIGTERM with
30 seconds of grace. Verify false readiness and HTTP 503
`cleanup_unconfirmed` throughout. End the sleep and verify recovery.
A would launch new work in this state, so there is no paired comparison.

Run the retained history series separately in the same block order.
Seed 10,000 real finished commands with A, verify confirmed markers and
restart on that history for each block. Remove only the additional
finished records between blocks. Startup time is outside the measurement.

**Current requests.** The measured builds predate
[ADR 0053](../adr/0053-serving-instance-identity.md). For a new command,
set `expected_instance_id` at construction from the `instance_id` observed
on `GET /v1/agent`. An omitted ID can produce HTTP 400 before the agent
checks cleanup readiness. Retained repeats keep
their original request ID and body. The [tracker](../../internal/tracker/start.go)
resolves them before checking the instance, containment and cleanup.

[ADR 0052](../adr/0052-linux-cgroup-recovery.md) requires a fresh
check at admission. A verified empty group permits work even if a
finished response still says `unconfirmed`. The
[recovery tests](../../acceptance/cgroup_recovery_linux_test.go)
exercise 503 for blocked starts and 409 for unsafe deletion while
retained replay remains available.
