# Python file reads over loopback HTTPS

On 2026-12-28 we measured peak traced Python allocations during file
reads and timed the installed-wheel resume case in isolation (Q87.4c,
FILE-1, FILE-2, [ADR 0054](../adr/0054-python-client.md)).
The [hosted run](https://github.com/bhilton/remote-agent/actions/runs/52409715260)
used client commit `c3f6560` with a separate
[measurement workflow and consumer](https://github.com/bhilton/remote-agent/commit/6b09df919c10417148c41c35a5f972db0fee6af8).

Each runner installed the wheel and connected to a local agent with
mutual TLS. After one warm-up per size, the consumer timed three reads
from opening the response through consuming and counting every byte.
Rates are medians in MiB/s. A separate read checked SHA-256 and the
64 KiB chunk bound while measuring peak Python allocations with
`tracemalloc`. The last column gives the median of ten runs of the new
resume case in the existing consumer, including file setup and checks.

| Runner | Python | 8 MiB rate | 128 MiB rate | Peak bytes, 8 MiB | Peak bytes, 128 MiB | Resume case (ms) |
|---|---|---:|---:|---:|---:|---:|
| ubuntu-24.04 | 3.14 | 1032.70 | 1028.45 | 218698 | 218700 | 4.840 |
| ubuntu-24.04-arm | 3.15 | 1132.06 | 1246.50 | 218666 | 218668 | 6.702 |
| windows-2022 | 3.14 | 884.34 | 787.99 | 218732 | 218734 | 31.186 |
| windows-latest | 3.15 | 1169.68 | 395.06 | 218708 | 218710 | 30.674 |

Peak traced allocations stayed near 214 KiB as file size grew sixteenfold.
This excludes native buffers, agent memory and any data retained by a
caller. The resume case reused the existing client. Its timing excludes
interpreter startup and installation.

The three 128 MiB reads on windows-latest ranged from 351 to 900 MiB/s.
These small samples use freshly written files and exclude destination
writes, hashing during timing and network distance. They cannot predict
throughput on a test farm or establish a performance target. For a
[resumable download](../../python/README.md#resume-a-file-download),
keep the source stable and verify the completed file against the
original size and digest.
