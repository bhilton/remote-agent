# Controller waits and network latency

2027-01-02 UTC · PERF-1, PROC-2, PROC-9, PROC-12, LOG-2 · [ADR 0044](../adr/0044-performance-measurements.md)

**Use bounded completion waits by default.** For a short command with
small output, combine submission, wait and output if the parent can
wait for the process ID. Otherwise hand the ID back promptly and include
output on the waiting GET. Follow stdout when a consumer can use it
before completion. The [hosted run] supports these framework choices
with the existing client.

## Short commands

Median milliseconds from submission to verified output. Each pair shows
cold / warm. The delayed Linux jobs averaged 20.8–21.0 ms per warmed
inspection, compared with 0.2–0.4 ms on ordinary Linux loopback.

| Target | Poll | Wait then read | Inline GET | Inline POST |
| --- | ---: | ---: | ---: | ---: |
| Ubuntu x86-64 | 104.6 / 102.9 | 17.5 / 15.9 | 17.5 / 15.1 | 17.0 / 15.7 |
| Same with delay | 206.2 / 164.2 | 105.7 / 63.7 | 84.6 / 42.9 | 78.1 / 36.3 |
| Ubuntu ARM64 | 105.6 / 103.5 | 20.3 / 18.7 | 19.4 / 17.9 | 20.0 / 18.2 |
| Same with delay | 206.5 / 164.3 | 105.6 / 63.7 | 84.8 / 43.0 | 79.9 / 38.1 |
| Windows Server 2022 | 109.4 / 107.1 | 61.7 / 58.9 | 60.4 / 59.8 | 59.7 / 57.9 |

All 40 inline POSTs returned a finished command with complete output in
one request. The waiting GET can overlap execution, so removing that GET
saved less on delayed links than removing the final read. A longer
command can return unfinished. Keep its ID and continue waiting. Check
`more` and [read any suffix](../../python/README.md#retrieve-captured-output).

## Five commands on one client

A [second run] checked 500 more short commands on fresh agents without
seeded history. Each burst began with a cold client and ran five commands
in sequence, verifying each before submitting the next. These are median
milliseconds across four bursts per method, reversing method order.
Timing includes per-command setup and verification inside the loop and
excludes client construction. Compare methods within each run because
the hosted machines and history differ between runs.

| Target with delay | Poll | Wait | Follow | Inline GET | Inline POST |
| --- | ---: | ---: | ---: | ---: | ---: |
| Ubuntu x86-64 | 996.4 | 414.7 | 502.5 | 282.8 | 250.5 |
| Ubuntu ARM64 | 884.2 | 351.5 | 458.3 | 250.0 | 198.9 |

All five inline POSTs completed in five requests over one connection
in every burst. Follow used 15 requests and six to ten socket connection
attempts across the tested conditions. All other strategies needed only
one connection per burst. A busy stream needs separate control capacity.
Connection counts alone cannot diagnose why a socket was replaced.

## Quiet and concurrent commands

For quiet work the warm median request count fell from 46–55 with
polling to eight with waits across the five conditions. On delayed
x86-64 Linux that reduced median HTTP traffic from 37,124 to 6,475
bytes. The one-second wait returns early on completion. Across the first run’s 500
commands, the largest observed interval from `finished_at` to receipt
was 19.0 ms for waits with a separate read, 60.7 ms with follow and
125.7 ms for polling. Every finished reply arrived within one second of
`finished_at`. All commands met their deadlines and returned the expected
bytes.

For two concurrent noisy commands on delayed Ubuntu x86-64, these are
warm medians in milliseconds per command and requests per pair.

| Strategy | First line | Finished reply | Verified output | Requests |
| --- | ---: | ---: | ---: | ---: |
| Poll | 1,377.3 | 1,356.5 | 1,438.4 | 26 |
| Wait | 1,343.8 | 1,323.0 | 1,404.9 | 8 |
| Follow | 86.0 | 1,323.1 | 1,323.5 | 8 |

Follow moved the transfer into the execution window. It left median
completion receipt almost unchanged. In the first run it opened one extra
connection per command in every condition. Other strategies opened one per cold
client and none per primed client. No additional connects were observed.
A quiet command offered no progress to act on during its sleep.

## Read-only recovery

Each cold scan inspected the request index and searched every page for
one unique request ID in the last record. The agent loaded 5,000
synthetic finished records before starting two identical commands with
distinct IDs. The controller verified the matched process ID, arguments
and timeout. No records changed during the four alternating pairs of
scans per condition.

| Median scan in ms | 100 per page, 52 GETs | 1,000 per page, 7 GETs |
| --- | ---: | ---: |
| Ubuntu x86-64 | 437.4 | 280.1 |
| Same with delay | 1,552.2 | 640.1 |
| Ubuntu ARM64 | 465.6 | 300.9 |
| Same with delay | 1,557.5 | 738.3 |
| Windows Server 2022 | 1,175.6 | 860.7 |

Prefer `limit=1000` for an exhaustive search when larger replies fit
the controller budget. Both sizes transferred about 2.35 MB. The slowest
scan took 1.57 seconds, within the [earlier trial's](2027-01-read-only-recovery.md#search-cost)
illustrative five-second budget. Longer records can fill the byte limit
first. Always follow continuations. A miss cannot exclude an in-flight
start. Reassess lookup only if real histories and links exhaust the
recovery budget.

## How to read the measurements

The [probe] used a locally built agent and installed Python wheel with
mutual TLS. The [workflow] ran under delegated cgroups on Ubuntu 24.04
x86-64 and ARM64 and job objects on Windows Server 2022. Each Linux job
repeated the comparison with netem delaying every loopback packet by
10 ms inside a private network namespace. Baseline came first. Windows
used ordinary loopback only. These are hosted measurements with no
induced loss, bandwidth cap, reconnect fault or agent replacement.
The serving instance started all measured commands.

| Strategy | After submission |
| --- | --- |
| Poll | Sleep 100 ms before each ordinary status GET, then read stdout. |
| Wait | Repeat a GET with a one-second completion wait, then read stdout. |
| Follow | Use the same completion waits while a separate reader follows stdout through normal exhaustion. |
| Inline GET | Request captured output on the waiting GET for a short command. |
| Inline POST | Ask for a one-second wait and captured output on submission itself. |

The controller inspected the target separately before binding requests.
In the first run each command used a fresh client, cold or primed with one
inspection. A pair used one client per lane. Order reversed between
repetitions. Each connection condition had four repetitions for short
commands and noisy pairs and two for quiet commands. Short commands
printed one five-byte line. Quiet commands slept 5.25 seconds first.
Each noisy tool flushed 32 blocks of 10 KiB at 40 ms intervals.

One monotonic clock measured submission to first complete line, receipt
of the finished record and final byte verification. Completion was
recorded independently of the live reader. Final verification required
matching IDs, ordinary zero exit, no stop, empty stderr, expected size
and exact stdout within 30 seconds. Follow also checked every offset.
Each runner had a 20-second timeout. Only the PROC-9 comparison used
wall time, from recorded `finished_at` to receipt on the same host.
It does not measure actual process exit.

The [rows] contain individual command timings in seconds. Calls, socket
connection attempts and HTTP bytes in both directions are totals per
batch, including both lanes for noisy work. Bytes exclude TLS handshakes
and framing. Linux resource samples cover the serving process. Block I/O
accounting can include reaped children and cross batch boundaries.

Across Linux conditions the 100-command samples used 590–680 ms of
agent CPU each. Resident snapshots ranged from 3,817 to 4,364 pages.
These coarse samples cannot rank strategies by resource cost. Target
resource counters were unavailable on Windows. The trial excludes
adopted commands and representative hardware. Keep [M4 targets](../plan.md#m4-performance) open.

Run `python3 waits/data/summary.py` and `python3 waits/data/bursts.py`
at the [data revision][rows] to check the rows and print the medians. For fresh measurements use
the workflow on disposable runners. Its trigger selects probe changes
on the experiment branch.

[second run]: https://github.com/bhilton/remote-agent/actions/runs/53260965335
[hosted run]: https://github.com/bhilton/remote-agent/actions/runs/53260221667
[workflow]: https://github.com/bhilton/remote-agent/blob/5135b66305fc3876ca3c7864c401e0352c2445cd/.github/workflows/waits.yml
[probe]: https://github.com/bhilton/remote-agent/blob/5135b66305fc3876ca3c7864c401e0352c2445cd/waits/probe.py
[rows]: https://github.com/bhilton/remote-agent/tree/9d744bdd6f7ca4414c5daf2c08f16a2520b9d12f/waits/data
