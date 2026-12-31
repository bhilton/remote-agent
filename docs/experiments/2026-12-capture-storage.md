# Captured output and control storage

On 2026-12-31 we compared output placement and source limits with the
unmodified agent at `651faa9`. **A separate directory did not protect
control writes. A separate volume did, provided both streams were under
control.** The second volume could still run out of space and lose
diagnostics. A normal exit gave no indication of that loss.

This investigation extends the [full state trials](2026-12-cgroup-full-state.md)
for PROC-3, PROC-5, PROC-6, PROC-11, OPS-6 and Q61. The
[design options](../review-2026-12-workload-supervision.md#output-and-deadlines)
remain proposals. [ADR 0005](../adr/0005-processes-write-output-directly-to-files.md)
describes the shipped capture policy.

## One command and a child

We gave state and bulk logs separate 4 MiB tmpfs mounts. A 256 KiB
test file on the state mount provided a way to restore capacity. It
remained allocated through the first observation. The workload tried
to write 8 MiB unless it deliberately limited output at the source.
It counted successful bytes outside both mounts and stayed alive after
a write failure. A child held the inherited streams open.

For each row we ran three independent trials of each action, 72 total.
The stop column counts HTTP 202 responses followed by `stopped`.
The recovery column counts runner-loss cases where cleanup reached
`confirmed` before freeing the test file. The third action let the
command and child exit normally. All 24 normal exits reported code zero.

| Output policy | Bytes available on state after writing | Stop | Recovery |
| --- | ---: | ---: | ---: |
| Default stdout capture | 0 | 0/3 | 0/3 |
| Application log beside state, both streams discarded | 0 | 0/3 | 0/3 |
| Application log on bulk volume, both streams discarded | 3,911,680 | 3/3 | 3/3 |
| Bulk log plus another 8 MiB attempted on captured stderr | 0 | 0/3 | 0/3 |
| Bulk log plus a short captured stderr report | 3,907,584 | 3/3 | 3/3 |
| Both streams discarded, no log | 3,911,680 | 3/3 | 3/3 |
| Writer limits stdout to 512 KiB and reports the omission on stderr | 3,383,296 | 3/3 | 3/3 |
| Same limit after seven retained 512 KiB captures | 0 | 0/3 | 0/3 |

All 12 failed stops returned 500 `disk_full`. The five-second runner
deadline then ended the tree. In the 12 full-state runner-loss cases
we killed only the runner. About 450 ms after its exit, lookup returned
500 `disk_full`, both workload processes were alive and cleanup readiness
was false. We then freed the test file. All 12 recovered automatically
with `interrupted` and confirmed cleanup. In the other runner-loss cases
we waited for the confirmation marker before reading the result. These
checks establish which cases needed relief. Timing varied by design.

The separate log accepted 4 MiB of the intended 8 MiB. In the short
report case the writer recorded the shortfall in 49 bytes on stderr.
With both streams discarded and no log, all 8 MiB of writes succeeded
and none of the bytes were retained. After seven earlier captures only
180 KiB remained for the eighth command. Even its short stderr report
failed. A per-command limit cannot reserve aggregate capacity.

After cleanup, deleting process history left every workload-owned log
in place. The framework must account for those files separately.

## Two concurrent workloads

In six more trials, two running parents each launched a tool after
a common gate opened. Each tool attempted 1 MiB on stdout and 1 MiB
on stderr. The observer made two successive `GET /v1/files/space` reads
before opening the gate. Each reading covered one tool's demand.
The gate allowed overlap without requiring a particular write order.

- With default capture both reads returned 3,899,392 available bytes.
  The pair needed 4,194,304. The files held 294,912 bytes less than
  intended. All six parent stops failed with `disk_full`. Both parents
  timed out in each trial.
- With parent capture discarded, each parent opened a distinct file on
  the bulk mount and passed it to its tool for both streams. Both reads
  returned 4,194,304 bytes. Each log reached 2 MiB. Bulk space reached
  zero while state retained 3,899,392 bytes. All six parent stops succeeded.

The tools had already exited when we stopped the parents. We checked
file sizes, without validating content or testing a stop during a write.
Separate capacity protected the control path. Log completeness still
depended on the available capacity and the writers.

## A kept child after deletion

In nine trials a helper inherited stdout. We waited for `released`,
deleted the process through the API, verified 204 followed by 404 and
checked that the process directory had gone. Only then did we let
the helper write. Each policy gave the same result three times.

| Policy | Observation while helper remained alive | Fresh start |
| --- | --- | --- |
| Direct capture | The open stdout file had zero links. Late writes consumed all 3,919,872 available state bytes. | 500 `disk_full` |
| Separate workload file, capture discarded | The bulk volume filled. State capacity was unchanged by the helper. | 201 |
| Both streams discarded, no file | Neither volume filled. | 201 |

All nine reported `process_cleanup_ready: true`. Intentional release
permits reuse under the cleanup policy. Readiness does not reserve storage.
In the direct case the space returned after the helper exited. We did
not retry the failed start. Linux history deletion cannot revoke an
already open output descriptor.

## Pipe limits

A separate Linux experiment exercised a possible pipe collector outside
the agent. In six runs a reader paused at 512 KiB of a 4 MiB burst.
After 250 ms the producer was still running and all 65,536 bytes of
pipe capacity were occupied. Resuming reads let the producer finish.

A helper inherited the write end. The empty pipe still showed no EOF
250 ms after the parent exited. Keeping the reader open delivered a
late write in three runs. Closing the reader caused `EPIPE` in the
other three. A collector needs a policy both for draining excess data
and for the lifetime of writers after command exit.

## Reproduction and limits

Use a disposable single-user Ubuntu guest. We used Ubuntu 24.04.5 ARM64,
kernel `6.8.0-147-generic`, 4 KiB pages, Python 3 and cgroup v2. The
developer agent listens on loopback without authentication. An ordinary
account ran the probes with a systemd user manager, delegation and
noninteractive sudo for mounting and unmounting the two test filesystems.
Keep the observer and logs outside the mounts. The wrapper bounds each
unit at 60 seconds. The kept-helper trials used default grace.
The other agent trials used zero grace.

The [experiment branch](https://github.com/bhilton/remote-agent/tree/experiment/capture-storage)
archives the scripts separately from the shipped code. Use the indicated
revisions in a disposable checkout. Build from the root with
`CGO_ENABLED=0 go build -o probes/capture/agent ./cmd/remote-agent`
or copy the matching cross-build beside the scripts. Run each combination
three times as `sh probes/capture/run.sh ACTION MODE`.

| Revision | ACTION | MODE |
| --- | --- | --- |
| [37d640f](https://github.com/bhilton/remote-agent/tree/37d640fc24ccaf9e850f1779cc77296b6433224e/probes/capture) | `stop`, `loss`, `exit` | `direct`, `same`, `isolated`, `stderr`, `summary`, `discard`, `bounded`, `retained` |
| [14a8c5f](https://github.com/bhilton/remote-agent/tree/14a8c5fc84173114fcfdccac562e76fddc0aca10/probes/capture) | `keep` | `direct`, `isolated`, `discard` |
| [12a9fb9](https://github.com/bhilton/remote-agent/tree/12a9fb96508789920c97f089a02308084a73cf72/probes/capture) | `pair` | `direct`, `isolated` |

The wrapper prints its scratch path. Check that each unit has stopped
and both mounts are gone before removing that directory. For the six
standalone pipe cases run once from the checkout root with an outer bound.

```sh
systemd-run --user --quiet --pipe --wait --collect \
  -p RuntimeMaxSec=25 -p KillMode=control-group \
  python3 -B "$PWD/probes/capture/pipe.py"
```

These tests establish behavior under controlled allocation pressure.
They do not measure physical disk throughput, delayed writeback, quota
enforcement, Windows handle semantics or the durability of diagnostics
across reboot. The experiment does not establish deployment thresholds.
