# Continuous Python log observation over loopback HTTPS

The [hosted run](https://github.com/bhilton/remote-agent/actions/runs/52540595492)
on 2026-12-29 UTC exercised the installed wheel at `81041c8` (Q87.5.2.2,
LOG-2 to LOG-4, CONN-4, [ADR 0054](../adr/0054-python-client.md)).
The [measurement workflow and consumer](https://github.com/bhilton/remote-agent/commit/a386c14fe00fe2a7675856d9705418d0b238deff)
ran separately from regular CI.

## Delivery latency

A local writer and the Python reader used the same monotonic clock.
After a quiet cursor, the writer appended numbered lines to a file,
recording the time just before each unbuffered write. The reader timed
each line through receipt of the complete batch containing its last
byte. It verified every sequence number in order and retained any
partial line across batches. All times below are milliseconds.
The 95th percentile uses the nearest rank.

Each runner delivered 60 writes with varying requested pauses of
71 to 207 ms in 34 nonempty batches. With a 5 ms pause between writes,
400 records arrived in nine nonempty batches on each runner.

| Runner | Python | 60 median | 60 p95 | 60 max | 400 median | 400 p95 | 400 max |
|---|---|---:|---:|---:|---:|---:|---:|
| ubuntu-24.04 | 3.14 | 147.093 | 239.197 | 250.208 | 127.902 | 239.812 | 251.028 |
| ubuntu-24.04-arm | 3.15 | 138.527 | 232.238 | 237.582 | 126.312 | 239.215 | 250.195 |
| windows-2022 | 3.14 | 139.990 | 233.224 | 240.993 | 128.639 | 240.032 | 251.406 |
| windows-latest | 3.15 | 137.727 | 231.163 | 237.981 | 131.453 | 237.677 | 250.194 |

Frequent writes had median latency close to half the agent's 250 ms
poll interval. A controller should expect several records together.
Scheduling, I/O, backlog and network transit can increase latency.
These observations establish no delivery deadline.

## Cancellation, resume and final collection

Each of ten trials timed resume from opening a fresh follow request
with a saved cursor through receipt of one already appended byte.
The reader saved that batch's cursor and waited with a 20-second
heartbeat. After a 50 ms pause and an independent
agent inspection, the controller timed cancellation through reader exit.
It appended another byte and timed finite collection from that batch's
cursor through normal exhaustion. Both reads verified their bytes.
These timings exclude disconnect detection and retry delays.

| Runner | Resume median / max (ms) | Cancel median / max (ms) | Final drain median / max (ms) | Added case (s) |
|---|---:|---:|---:|---:|
| ubuntu-24.04 | 1.943 / 2.304 | 0.278 / 0.315 | 0.797 / 1.161 | 2.097 |
| ubuntu-24.04-arm | 1.428 / 1.816 | 0.183 / 0.278 | 0.455 / 0.854 | 1.834 |
| windows-2022 | 3.350 / 18.174 | 50.761 / 53.523 | 1.842 / 2.254 | 1.995 |
| windows-latest | 3.095 / 25.717 | 48.180 / 61.463 | 1.165 / 1.878 | 1.870 |

Windows checks for cancellation during quiet TLS reads at intervals
of up to 100 ms. The phase of the read affects the delay.
This interval sets no deadline for reader exit
([live output experiment](2026-12-python-live-output.md)).

The last column times a separate installed-wheel acceptance case once
per runner. It includes a one-second quiet heartbeat, starting a
writer, a TCP relay disconnect during a 512 KiB record, resume, rotation,
inspection, stop, cancellation and final drain. Shared setup such as
building the wheel and starting the agent is excluded.

The [current consumer](../../python/tests/consumer.py) keeps evidence
and the cursor in memory through reconnection and checks a late append
in the final drain. Recovery after a controller crash depends on the
framework [committing events and their opaque cursor together](../../python/README.md#follow-application-logs-continuously).
