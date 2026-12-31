# Verified Python uploads over loopback HTTPS

The [hosted run](https://github.com/bhilton/remote-agent/actions/runs/52413134346)
on 2026-12-29 UTC measured throughput, Python allocations and the cost
of the installed-wheel upload case (Q87.4d, FILE-1, FILE-2,
[ADR 0054](../adr/0054-python-client.md)). It used client commit
`9be9a03` with a separate [measurement workflow and
consumer](https://github.com/bhilton/remote-agent/commit/484cd726f0288d79ca81bfa19bdb1c35bbc5dc0a).

The consumer opened a freshly written source file before timing
[`agent.files.write`](../../python/README.md#upload-a-file) with the
known size. Each call included reading the source,
mutual TLS transport over loopback, hashing on both ends, flushing and
replacing the destination, and verifying the reply. Rates are medians
of three replacements after one warm-up per size. A separate upload
measured peak Python allocations with `tracemalloc`. The consumer checked
each returned digest against the known input after stopping the timer.
It also requested a separate target checksum after each set.

| Runner | Python | 8 MiB (MiB/s) | 128 MiB (MiB/s) | Peak bytes, 8 MiB | Peak bytes, 128 MiB | Upload case (ms) |
|---|---|---:|---:|---:|---:|---:|
| ubuntu-24.04 | 3.14 | 112.47 | 103.22 | 139450 | 139452 | 11.942 |
| ubuntu-24.04-arm | 3.15 | 191.94 | 186.80 | 139250 | 139252 | 3.371 |
| windows-2022 | 3.14 | 81.47 | 111.81 | 139568 | 139570 | 27.208 |
| windows-latest | 3.15 | 87.73 | 113.73 | 139376 | 139378 | 25.660 |

Peak traced allocations stayed near 136 KiB as size grew sixteenfold.
The trace excludes native buffers, agent memory and source preparation.
Disk behavior and scheduling vary across hosted runners. For example,
the three 128 MiB uploads on windows-latest ranged from 73 to 119 MiB/s.
These samples cannot establish a throughput target for a remote device.

The last column gives the median of ten repetitions of the added CI
case, including creation, replacement, a short source and readback.
It shared the existing wheel, interpreter and agent. The current file
consumer runs the small functional case once per invocation.
