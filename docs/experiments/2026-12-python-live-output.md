# Python live output over loopback HTTPS

The [hosted run](https://github.com/bhilton/remote-agent/actions/runs/52528518915)
on 2026-12-29 UTC exercised the installed wheel at `dda2686` (Q87.5.1,
PROC-4, LOG-1, LOG-3, CONN-4, [ADR 0054](../adr/0054-python-client.md)).
The [measurement workflow, consumer and test program](https://github.com/bhilton/remote-agent/commit/62aba885468673d1d585932caf836dedad421229)
ran separately from normal CI.

## Live delivery and cancellation

The reader waited for a heartbeat before releasing a quiet command.
The command wrote 40 numbered timestamps to stdout with varying delays
of 111 to 181 ms to sample different phases of the output poll.
The test program recorded the host wall clock just before each write
with Go's `UnixNano`. The consumer used Python's `time_ns` on the same
host when it received the complete line. It checked the order and
verified that the command was still running.

For each of ten trials the consumer opened a quiet stderr stream with
a 20-second heartbeat, started a reader and inspected the agent on
the same client. It timed cancellation through the reader's context
exit using a monotonic clock. The command kept running.

| Runner | Python | Delivery median (ms) | Delivery max (ms) | Cancel median (ms) | Cancel max (ms) | Added case (s) |
|---|---|---:|---:|---:|---:|---:|
| ubuntu-24.04 | 3.14 | 47.292 | 97.089 | 0.226 | 0.252 | 1.350 |
| ubuntu-24.04-arm | 3.15 | 44.634 | 99.678 | 0.278 | 0.303 | 1.325 |
| windows-2022 | 3.14 | 45.023 | 96.358 | 39.859 | 45.325 | 1.403 |
| windows-latest | 3.15 | 44.826 | 98.422 | 54.972 | 63.182 | 1.569 |

Cancellation followed a 50 ms pause and an inspection on each trial.
The phase of a Windows read when cancellation starts affects the delay.

The last column times one execution per runner of the live output case
in the command consumer. It includes waiting for a one-second
heartbeat, cancelling stderr and stopping the command with stdout open.
It excludes building the wheel, starting the agent and other shared
setup. The case runs once per command consumer invocation.

## Reading a backlog

A finished command left a known byte pattern in stdout. The consumer
verified the SHA-256 during a warm-up read and then timed three full
reads through the framed live endpoint. Rates are medians and include
opening the stream, checking offsets and consuming the response to
completion. A separate read measured peak traced Python allocations
with `tracemalloc`, excluding native buffers and agent memory.

| Runner | 8 MiB (MiB/s) | 128 MiB (MiB/s) | Peak bytes, 8 MiB | Peak bytes, 128 MiB |
|---|---:|---:|---:|---:|
| ubuntu-24.04 | 707.06 | 934.46 | 268668 | 267636 |
| ubuntu-24.04-arm | 615.81 | 754.94 | 267655 | 267645 |
| windows-2022 | 298.09 | 448.75 | 268006 | 267849 |
| windows-latest | 485.96 | 587.45 | 268348 | 269180 |

These are loopback observations. Network delays, scheduling and target
I/O can affect delivery. Backlog throughput measures how quickly the
reader can catch up when all the bytes are already available. To
[resume captured output](../../python/README.md#follow-live-output)
after a disconnect, track the byte offset actually retained for each
process and stream.

## Windows cancellation probes

On Windows Server 2022 with Python 3.14 and windows-latest with Python
3.15, the [first exercise](https://github.com/bhilton/remote-agent/actions/runs/52526823217)
waited for the 20-second heartbeat despite cancellation. A
[directional shutdown probe](https://github.com/bhilton/remote-agent/actions/runs/52527208300)
requested shutdown 200 ms into a four-second quiet interval.
Read shutdown returned successfully, but the read took four seconds.
Closing the write direction too woke the reader within 2 ms of shutdown
when the agent was reachable.

A [silent TLS peer](https://github.com/bhilton/remote-agent/actions/runs/52527522376)
kept its end open without sending anything. With both read-only and
full shutdown the three-second read timed out about 2.8 seconds after
the shutdown request. Relying on the peer to close would leave the
controller waiting when connectivity fails. The Windows client checks
for cancellation during live TLS reads at intervals of up to 100 ms.
This interval does not set a wall-clock bound on thread scheduling
or cleanup.
