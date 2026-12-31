# Temporary failures when resuming a log cursor

At `c1041b7`, reconnecting to the same append-only file during a temporary
open failure can report `lost` and discard a recoverable position. The
[file event contract](../../api/openapi.yaml) describes `lost` as a file
that cannot be found or no longer contains the delivered bytes. Neither
condition held in these observations (LOG-3, LOG-4,
[ADR 0033](../adr/0033-following-files.md)).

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

In [look.go](../../internal/follow/look.go), `look` consumes saved
positions on the first pass. `openIfSame` returns nil for a failed open
or verification read as well as for an absent identity or changed bytes.
If no candidate succeeds, `resumeFile` reports `lost`. Discovery can
then start a matching path at zero. A renamed file outside the pattern
cannot be rediscovered this way. [Cursor construction](../../internal/follow/follower.go)
has neither a pending position nor a verified handle for the old offset.

These observations concern identities still visible to the agent.
They do not establish what happened when identity lookup itself failed.
