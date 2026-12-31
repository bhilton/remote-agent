# Staging test inputs through the HTTP API

Development experiment on 2026-12-18 at `8c5b2c8` for FILE-1 and FILE-2.
The [framework review](../review-2026-12-framework-api.md#conclusions-and-limitations)
asks when the number of files justifies a different transfer strategy.
These measurements predate the supported Python client and set no PERF-1
target under [ADR 0044](../adr/0044-performance-measurements.md).

## Method

A temporary Python 3.15.3 driver used the standard library on an Apple M1
development machine running macOS 27.3 (26C62), APFS temporary storage.
Storage model, background load and scanning state were uncontrolled.
The agent ran in developer mode on loopback, built with Go 1.27.5 and
`CGO_ENABLED=0`. Four HTTP/1.1 connections were warmed with agent lookups.
The driver checked socket reuse at the end.

Each input set was already in memory. The scratch directory and one empty
child existed before each run. Each method started with the same files
absent or, for updates, with the same previous contents.

| Input | Data sent by individual PUTs | PUT count |
| --- | --- | ---: |
| Configuration | 10 files of 1 KiB | 10 |
| Small files | 1,000 files of 1 KiB | 1,000 |
| Large payload | A synthetic 32 MiB file with mode `0755` and 20 files of 64 KiB | 21 |
| Known changes | Replace 10 of 1,000 existing 1 KiB files | 10 |

The driver assigned mode `0644` except for the executable fixture.
For each workload it tried serial PUTs, four workers with one connection
each and files distributed round-robin, then an uncompressed tar. The tar
case included packing in memory, uploading one temporary archive outside
the destination and starting a tracked `/usr/bin/tar -xf` in the destination
with `wait=finished`. It required exit code zero. The first archive created
the temporary file and later uploads replaced it. The method used two
requests per sample. It requires a trusted archive, a suitable extractor
and extra disk space for the archive.

Each method ran once to warm up and five times for measurement. A second
pass requested a 2 ms sleep before each HTTP request on each worker.
Scheduling can extend that delay. This models a fixed request cost only.
It does not simulate remote bandwidth, packet loss or TLS.

Elapsed time used a monotonic clock and included checking each PUT's
returned SHA-256 against the local payload. Outside the timer the driver
verified all resulting bytes, modes, entry count and the empty directory,
then reset the files. The update subset was known in advance. Discovery,
directory creation, scratch cleanup and process record removal were
excluded. The trial did not measure CPU or crash recovery.

Individual PUTs flush a temporary file and replace the destination. The
extractor writes files under its own rules and may leave a partial tree.
These timings compare time until the framework can launch against a private
directory. They do not establish equal durability or visibility to readers.

## Results

All content, mode and connection checks passed. With no added delay,
four workers saved about 3.18 seconds over serial transfer for 1,000
files. Tar saved a further 5.54 seconds. For the large payload the
difference between four workers and tar was only 29.5 ms. For ten known
replacements it was 17 ms. The two ten-file archives were 20,480 bytes
each. The thousand-file archive was 1,546,240 bytes and the large archive
was 34,877,440 bytes.

Keep individual uploads for small sets and known changes. For large sets
of small files, evaluate a framework-built archive in a fresh directory
when the target provides a compatible extractor. Confirm the gain on
representative machines with the actual network and scanning environment.
The framework chooses how to stage a tree (Q92 in the
[plan](../plan.md#verify-the-combined-workflow)). The Python client
supports [individual uploads](../../python/README.md#upload-a-file).
Its [archive operation](../../python/README.md#collect-a-directory-archive)
downloads results. The tar upload here relied on a separate extraction
command on the target.

### Samples in milliseconds

| Input | Requested delay per request | Method | Median | Elapsed samples |
| --- | ---: | --- | ---: | --- |
| Configuration | 0 | Serial | 83.9 | 88.0, 83.9, 81.1, 87.9, 82.9 |
| Configuration | 0 | Four | 65.4 | 63.0, 65.4, 72.1, 49.2, 87.0 |
| Configuration | 0 | Tar | 41.7 | 41.7, 44.1, 43.6, 39.0, 40.9 |
| Configuration | 2 | Serial | 112.2 | 100.7, 112.2, 110.1, 113.8, 115.7 |
| Configuration | 2 | Four | 85.0 | 76.6, 110.2, 89.4, 79.2, 85.0 |
| Configuration | 2 | Tar | 55.3 | 50.7, 54.7, 55.3, 57.9, 58.1 |
| Small files | 0 | Serial | 8882.5 | 8882.5, 8986.2, 9430.9, 8214.4, 7765.0 |
| Small files | 0 | Four | 5706.3 | 5441.8, 5706.3, 5642.2, 5750.2, 5831.0 |
| Small files | 0 | Tar | 166.0 | 160.7, 167.0, 166.9, 165.4, 166.0 |
| Small files | 2 | Serial | 9793.6 | 9600.6, 9694.4, 9793.6, 9907.5, 10506.4 |
| Small files | 2 | Four | 5709.3 | 6097.0, 5965.2, 5384.2, 5709.3, 5299.0 |
| Small files | 2 | Tar | 172.0 | 171.8, 171.9, 172.7, 172.0, 173.0 |
| Large payload | 0 | Serial | 207.3 | 224.7, 207.3, 243.1, 176.5, 201.8 |
| Large payload | 0 | Four | 150.0 | 157.5, 150.0, 148.0, 161.8, 149.1 |
| Large payload | 0 | Tar | 120.5 | 125.7, 127.0, 120.2, 120.5, 120.4 |
| Large payload | 2 | Serial | 243.8 | 243.8, 228.0, 232.5, 262.6, 281.6 |
| Large payload | 2 | Four | 152.8 | 172.3, 151.1, 152.8, 171.7, 143.8 |
| Large payload | 2 | Tar | 129.5 | 129.1, 128.4, 131.1, 129.5, 146.9 |
| Known changes | 0 | Serial | 62.6 | 62.6, 62.3, 62.1, 63.0, 63.1 |
| Known changes | 0 | Four | 52.6 | 52.6, 43.8, 42.9, 55.0, 57.3 |
| Known changes | 0 | Tar | 35.6 | 35.8, 35.8, 35.2, 35.6, 34.7 |
| Known changes | 2 | Serial | 84.3 | 87.8, 94.4, 84.3, 82.4, 83.1 |
| Known changes | 2 | Four | 51.2 | 45.0, 56.5, 40.4, 51.2, 51.3 |
| Known changes | 2 | Tar | 41.1 | 41.7, 40.9, 41.1, 44.0, 40.0 |
