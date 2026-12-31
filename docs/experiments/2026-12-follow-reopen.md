# Temporary failures when resuming a log cursor

At `c1041b7`, reconnecting to the same append-only file during a temporary
open failure reported `lost` and discarded a recoverable position. The
[file event contract](../../api/openapi.yaml) describes `lost` as a file
that cannot be found or no longer contains the delivered bytes. Neither
condition held in these observations (LOG-3, LOG-4).

Under [ADR 0033](../adr/0033-following-files.md), if the saved identity
remains visible but temporarily unreadable, the agent reports a path
error and keeps the position pending in the cursor.
[TestFollowRetainsUnreadablePosition](../../acceptance/follow_reopen_test.go)
checks recovery across restart while another file advances. If a
replacement takes the name and no matching alias remains, the agent
tries to drain the original immediately.
[TestPendingResumeAbandonsFailedDrain](../../internal/follow/reopen_test.go)
checks that a failed drain produces a distinct path error and releases
the position.

## Temporary read denial

A [Go client probe](https://github.com/bhilton/remote-agent/actions/runs/52870088999)
used running agents in developer and mutual TLS modes. It ran locally
on macOS and on hosted Ubuntu 24.04 x86-64 and Windows Server 2022 and
2025. Each run used isolated files. Unix permissions temporarily denied
reading. A Windows writer temporarily withheld read sharing. The probe
verified that the file identity still matched and a fresh open failed.

1. Read `first` from A and `base` from B. Save the completed cursor.
2. Deny reads of A and append `more` to B. Resume both continuously and
   once. Wait for each response's first complete cursor batch.
3. Both responses reported A lost at 5 and a path error for A. Both
   delivered `more` from offset 4 of B.
4. Append `tail` to A and restore access. Verify the original identity
   and the complete contents `firsttail`.

| Observation after restoration | A | B |
| --- | --- | --- |
| Continue the resumed stream | `firsttail` from 0 | No further data |
| Reconnect with either cursor issued during denial | `firsttail` from 0 | No further data |
| Reconnect with the original cursor | `tail` from 5 | `more` from 4 |

Deleting A and resuming the original cursor produced `lost` without the
path error. Retrying the original cursor after committing B's progress
replays B. The cursor is shared across the files.

## Distinguishing a failure to verify the saved bytes

A [Windows package probe](https://github.com/bhilton/remote-agent/actions/runs/52870291143)
locked the five delivered bytes after appending `tail`. On both images
the open succeeded and the verification read failed. The uninterrupted
reader reported a read error and retained offset 5. The resumed reader
reported `lost`, `found` at 0 and a read error, retaining offset 0.
After unlock they delivered `tail` and `firsttail`, respectively.

## Rename gap

A [package probe](https://github.com/bhilton/remote-agent/actions/runs/52870430397)
on macOS and hosted Ubuntu 24.04 x86-64 and ARM64 followed only `app`, renamed it to `archive` in the same directory and
left `app` vacant. The same identity remained visible. During denial,
resume emitted only `lost` at 5 and its cursor had no positions. After
restoring access and appending `tail`, the resumed follower delivered
nothing on the next pass. The uninterrupted reader and a fresh resume
from the original cursor both delivered `tail` at 5. With the name
unchanged the resumed follower instead replayed `firsttail`.

## Cause

At `c1041b7` in [look.go](https://github.com/bhilton/remote-agent/blob/c1041b7df1d325ebe6d0276747f19b1638481ad6/internal/follow/look.go), `look` consumes saved
positions on the first pass. `openIfSame` returns nil for a failed open
or verification read as well as for an absent identity or changed bytes.
If no candidate succeeds, `resumeFile` reports `lost`. Discovery can
then start a matching path at zero. A renamed file outside the pattern
cannot be rediscovered this way. Cursor construction
has neither a pending position nor a verified handle for the old offset.

These observations concern identities still visible to the agent.
They do not establish what happened when identity lookup itself failed.

## Regression checks

The [baseline run](https://github.com/bhilton/remote-agent/actions/runs/52872623254)
reported `lost` at 5 in both modes on all four runners. The
[recovery test](https://github.com/bhilton/remote-agent/actions/runs/52874116088)
commits a one-shot cursor while A is blocked and B advances. After an
agent restart the continuous reader sees B at 8, then only `tail` at 5
from A when access returns. Each mode runs three times per platform.
Package tests use a Windows byte-range lock for verification failures
and Unix permissions for open failures. A controlled clock advances
between busy batches to check both retry spacing and eventual recovery.

## Cost at the file limit

The [hosted comparison](https://github.com/bhilton/remote-agent/actions/runs/52874073061)
ran `c1041b7` then the candidate on each runner with the same
[temporary probe](https://github.com/bhilton/remote-agent/tree/325d729a6c09f661ce65e6a08325d3c00e69e23e/probe).
Each of 256 files matching `*.log` had four delivered bytes and one
append byte. For gaps, all 256 moved to nonmatching names in the
same directory. Denial used file permissions or Windows sharing.
The busy run had 255 blocked files and one delivering 32 MiB.

Times in milliseconds show baseline → candidate. Reconnect is the
median first pass of three fresh followers, excluding construction.
Poll is the median of ten subsequent explicit passes. The busy row is
one continuous run with a 250 ms interval. Timings include cursor
emission and call counters, exclude HTTP, and vary on hosted machines.

| Case | Ubuntu x64 | Ubuntu ARM64 | Windows 2022 | Windows latest |
| --- | ---: | ---: | ---: | ---: |
| Healthy reconnect | 4.69 → 4.56 | 3.09 → 3.17 | 18.00 → 19.26 | 35.21 → 33.27 |
| Healthy poll | 1.67 → 1.72 | 1.03 → 1.06 | 9.63 → 9.09 | 15.28 → 15.90 |
| Denied reconnect | 165.94 → 3.65 | 96.69 → 2.16 | 1150.90 → 16.16 | 1940.44 → 26.87 |
| Denied poll | 1.98 → 2.99 | 1.00 → 1.90 | 10.47 → 15.47 | 17.31 → 27.00 |
| Gap reconnect | 101.73 → 103.44 | 61.66 → 61.50 | 596.03 → 601.21 | 1037.55 → 1041.87 |
| Denied gap reconnect | 166.18 → 101.66 | 95.14 → 60.05 | 1131.13 → 601.76 | 1981.51 → 1016.96 |
| Busy run | 242.55 → 56.73 | 136.74 → 36.96 | 1487.58 → 265.49 | 2516.27 → 500.04 |

- With all names unchanged and denied, directory searches fell from
  256 to zero per reconnect and open attempts from 1,024 to 256.
  Each subsequent poll still tried 256 opens. Rechecking identities
  increased identity lookups from 256 to 512 per poll. The candidate
  retained 256 positions and zero handles. On recovery it delivered
  256 bytes. The baseline delivered 1,280, including history.
- The first gap search still read the directory 256 times. With access
  denied the candidate reused the locations on subsequent polls, with
  no further directory searches. After recovery it delivered 256 bytes.
  The baseline dropped the positions and delivered nothing.
- The busy run took 32 batches. Opens fell from 8,926 to 256 on Linux
  and 511 on Windows. Both Windows runs retried the 255 blocked files
  once during delivery. Both versions held one file open and reported
  each blocked file's error once.
