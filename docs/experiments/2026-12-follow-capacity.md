# One-shot log collection at capacity

Under [ADR 0033](../adr/0033-following-files.md) (LOG-3, LOG-4), the
first cursor matters because a client can disconnect there.
[TestFollowOnceAtCapacity](../../acceptance/follow_capacity_test.go)
checks that a short drain frees a slot for the replacement at offset
zero before that cursor, without a warning. If the drain still occupies
the last slot, the agent warns before that cursor even if a later pass
recovers the replacement.
[TestOnceAtCapacityWarnsBeforeCommittingLongDrain](../../internal/follow/capacity_test.go)
checks for one warning in the first group and delivery of both files.

## Reproduction

[On e72920c](https://github.com/bhilton/remote-agent/actions/runs/52901981957),
collect 256 files matching `*.log`, rename `000.log` to `000.log.1`
and write an 11-byte replacement. Resume with `once=true`. The old
handle occupied the last slot at discovery. The agent reported a
capacity error and ended after draining the old file without delivering
the replacement. Both modes reproduced the error on all four runners.

The [hosted regression](https://github.com/bhilton/remote-agent/actions/runs/52902657051)
ran three times per mode per runner. The first group included the
replacement at zero without a capacity warning. The next group delivered
its 11 bytes. Moving the replacement outside the pattern and resuming
from the first cursor recovered the same bytes. A fresh wildcard search
alone could not find that file.

## Cost

The [comparison](https://github.com/bhilton/remote-agent/actions/runs/52902659746)
ran the baseline and candidate in sequence on each runner with the
[same probe](https://github.com/bhilton/remote-agent/tree/d328d7af87697aba513ea94e4ceb554228bf83f1/probe).
Each saved position covered four bytes. The overflow case added a
257th file. Both rotation cases replaced a file as above. The long
drain also appended 2 MiB plus one byte to the old file.

Median milliseconds for seven runs, baseline → candidate. Each run
timed `Follower.Run` with a fresh follower, including cursor creation
and call counters. Setup, cursor decoding and HTTP were outside the
timer. Hosted timings vary. The single-file case approached the timer
resolution on Windows.

| Case | Ubuntu x64 | Ubuntu ARM64 | Windows 2022 | Windows latest |
| --- | ---: | ---: | ---: | ---: |
| One file | 0.394 → 0.309 | 0.298 → 0.302 | 0.599 → 0.530 | 0.531 → 0.574 |
| 256 unchanged | 2.681 → 2.804 | 3.119 → 3.023 | 29.682 → 27.881 | 35.113 → 37.512 |
| Rotation | 2.989 → 4.239 | 3.241 → 4.764 | 28.637 → 39.816 | 35.005 → 52.467 |
| Overflow | 2.783 → 2.843 | 3.020 → 3.291 | 28.142 → 26.265 | 34.659 → 34.972 |
| Long drain | 5.785 → 7.099 | 6.064 → 7.588 | 51.389 → 67.189 | 68.254 → 86.418 |

Counts agreed across all runs and targets.

- Unchanged files and overflow took one pass and one wildcard expansion
  in both versions. Overflow produced one warning and 256 positions.
- Rotation took two passes instead of one. The long drain took four
  instead of three. Each added one open, one wildcard expansion and
  256 identity lookups. Each searched the directory for the old file
  once in both versions.
- Both rotations delivered the additional 11 bytes and ended with 256
  positions instead of 255. The short drain avoided the warning. The long
  drain kept one warning because the first cursor could not yet cover
  the replacement ([ADR 0033](../adr/0033-following-files.md)).
