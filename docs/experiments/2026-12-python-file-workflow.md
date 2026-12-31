# Installed-wheel file workflow

The [hosted run](https://github.com/bhilton/remote-agent/actions/runs/52463305277)
on 2026-12-29 UTC measured the additional integration case for Q87.4f
(FILE-1 through FILE-5, [ADR 0054](../adr/0054-python-client.md)).
It used client commit `2df9699` with a separate
[measurement workflow and consumer](https://github.com/bhilton/remote-agent/commit/4ee5b65d89fcbeb862b79520fe7fa1c637b98390).

The consumer used the same installed wheel, HTTPS agent and client as
the command tests. Each run created an exclusive
[workspace](../../python/README.md#prepare-a-workspace-and-collect-evidence),
uploaded 65,792 bytes, then launched a tracked program that wrote two copies
of the input into a result file. The consumer requested a checksum
with a separate read timeout, read the second half by offset and
collected just the result in a tar archive. It verified the member
and its digest before removing the workspace and checking its absence.

| Runner | Python | First (ms) | Median (ms) | Range (ms) |
|---|---|---:|---:|---:|
| ubuntu-24.04 | 3.14 | 652.312 | 13.793 | 13.419–652.312 |
| ubuntu-24.04-arm | 3.15 | 31.113 | 15.426 | 14.249–31.113 |
| windows-2022 | 3.14 | 140.026 | 79.655 | 74.437–140.026 |
| windows-latest | 3.15 | 92.550 | 78.719 | 76.603–92.550 |

The first run was the slowest on every runner. It followed agent
inspection on an existing client. On Ubuntu x86-64 even the later
runs varied from 13 to 138 ms. The samples do not isolate the cause
of the variation.

Each row covers ten consecutive runs with a fresh request ID each
time. The median includes the first run. The current command consumer
runs this workflow once per invocation.

The interval includes command startup, completion and
all file operations. It excludes provisioning, building and installing
the wheel, interpreter startup and the initial inspection, which the
existing command case shares. It measures the added case in isolation.
Runner scheduling and other CI steps affect total workflow duration.
