# Python directory archives over loopback HTTPS

The [hosted run](https://github.com/bhilton/remote-agent/actions/runs/52459493595)
on 2026-12-29 UTC exercised the installed wheel from `55bfdf6` against
the agent on the same runner (Q87.4e, FILE-4, [ADR 0054](../adr/0054-python-client.md)).
The [measurement workflow and consumer](https://github.com/bhilton/remote-agent/commit/ab0caab8f497fba430c94996ebe4442a22298122)
ran separately from ordinary CI.

For each tree the consumer first saved an archive to disk and checked
the member names, sizes and contents. It then timed three complete
downloads, counting bytes through HTTP completion. After each timing
it compared the count with the saved archive size. Rates use
the median duration and source bytes, excluding tar overhead from the
byte count. The small tree holds 1,024 files of 1 KiB each. Its median
elapsed time includes traversing and opening the files.

| Runner | Python | 8 MiB (MiB/s) | 128 MiB (MiB/s) | Small tree (ms) | Peak bytes, 8 MiB | Peak bytes, 128 MiB | Peak bytes, small tree | Archive case (ms) |
|---|---|---:|---:|---:|---:|---:|---:|---:|
| ubuntu-24.04 | 3.14 | 836.59 | 814.10 | 19.10 | 202511 | 202513 | 141036 | 4.331 |
| ubuntu-24.04-arm | 3.15 | 943.93 | 1154.99 | 16.11 | 202445 | 202447 | 141005 | 4.634 |
| windows-2022 | 3.14 | 911.00 | 820.50 | 54.77 | 202545 | 202547 | 141070 | 11.821 |
| windows-latest | 3.15 | 1064.59 | 1165.35 | 42.03 | 202487 | 202489 | 141047 | 12.698 |

Peak traced memory stayed near 198 KiB when the file grew sixteenfold.
Individual samples varied. On windows-latest the three 128 MiB reads
took 202, 110 and 109 ms.

Each peak comes from a separate download with `tracemalloc`. This
measures Python allocations during streaming and excludes native
buffers, agent memory and any storage a caller uses to retain the tar.
The timed reads used warm files and discarded chunks. These results
cannot predict network or destination disk throughput on a test device.
See [archive collection](../../python/README.md#collect-a-directory-archive)
for saving and checking an archive before publishing it.

The last column measures the added installed-wheel case inside the
existing process, sharing its agent and connection pool. It includes
tree setup, early close, filtered download and member checks, an empty
selection and an invalid pattern. It is the median of ten repetitions,
excluding temporary directory allocation and cleanup. It does not
measure changes in overall workflow wall time.
