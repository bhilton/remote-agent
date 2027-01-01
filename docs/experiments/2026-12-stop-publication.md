# Concurrent reads of a stop request on Windows

2026-12-21. PROC-5, CONN-4 and [ADR 0029](../adr/0029-runner-lock-and-control-files.md).
The first stop request must stand. Every caller and the final process
record must agree on its time.

## How the operations overlap

[Tracker.Stop](../../internal/tracker/stop.go) reads the process before
asking for a stop. Only the check for an existing request and the write
of a new one take the writer lock. A second caller can therefore enter
[completeStop](../../internal/process/process.go) during the first write.
It tries to read the request before it ever takes that lock.

The [writer](../../internal/state/listen.go) flushes and closes a temporary
file, then renames it to `control/stop.json`. On Windows, Go 1.27.5 uses
`MoveFileEx` for this rename. The new name can be visible while Windows
still has the file open with delete access.
[Microsoft describes this interval](https://devblogs.microsoft.com/oldnewthing/20211022-00/?p=105822).
At `d8e5b12` the record reader used `os.ReadFile`, which shared read
and write access only. While the rename handle was open, that combination
could fail with `ERROR_SHARING_VIOLATION` (32).

The rename itself could succeed. The retry in `RenameReplacing` concerns
a failed rename and never sees the reader's error. A caller could receive
an error even though the runner had a valid stop request.

## Isolating the conflict

Both hosted images ran Go 1.27.5 on amd64 with cgo disabled. The probes
at `4fc9071` used the production code at `d8e5b12`. The relevant tracker,
process, state and runner packages were unchanged from `6fa9cd6`.

For each of 300 fresh process directories per image, eight readers called
`Dir.StopRequest` until the writer signalled completion or they got a
record or an error. One writer called `Dir.RequestStop` once. No runner,
HTTP server or competing writer was present. A separate read after the
writer returned and all readers finished checked the recorded time.

| Hosted Windows Server | Publications with a conflict | Opens returning error 32 | Of those, observed before writer signalled completion | Correct reads after completion |
| --- | ---: | ---: | ---: | ---: |
| 2022 | 300/300 | 2,391 | 2,390 | 300/300 |
| 2025 | 300/300 | 2,399 | 2,398 | 300/300 |

Readers ignored a missing file before publication. No other errors or
incorrect times occurred. The completion flag measures when a reader
observed the result. It cannot time the exact closing of a kernel handle.

A second probe held an extra handle across a rename. It allowed all
sharing and varied only the access requested by the holder. Both images
gave the same results.

| Holder access | Ordinary record read | Read open sharing read and write | Same open also sharing delete |
| --- | --- | --- | --- |
| None | Correct time | Success | Success |
| Delete | Error 32 | Error 32 | Success |

After closing the holder the ordinary read returned the correct time.
This control extends the conflicting handle lifetime deliberately. The
first probe used the ordinary rename with no extra handle.

## Tracker and live HTTP reproduction

At `4fc9071` both commands passed on both images with the original eight
calls per iteration.

```sh
go test -count=100 -run '^TestStopFromSeveralRequestsAtOnce$' ./internal/tracker
go test -count=100 -run '^TestStopRequestsAtTheSameMoment$' ./acceptance
```

At `7b2ef56` the same cases used 32 callers and `-count=50`. Caller
`i` slept for `i * 250µs` before calling Stop, for `i` from 0 through 31.
This spread the initial reads across publication without changing the
agent or delaying the writer. Each case made 1,600 calls per image.

| Hosted Windows Server | Tracker iterations failing | Failed tracker calls | HTTP iterations failing | HTTP 500 responses |
| --- | ---: | ---: | ---: | ---: |
| 2022 | 13/50 | 16 | 15/50 | 22 |
| 2025 | 32/50 | 47 | 22/50 | 38 |

All failed calls reported a sharing violation opening `control/stop.json`.
The live agent returned `internal`. No case reported different timestamps
among successful replies and the final record. The deliberately staggered
workload establishes reachability, not a failure rate for deployed agents.

The evidence identifies a read during publication as sufficient to cause
the failure. There was no handle trace of the original incident. These
measurements do not establish the frequency of overlap in other readers,
including the [runner](../../internal/runner/supervise.go), which uses
its own clock if it cannot read the request time.

## Current regression coverage

The [stop reader](../../internal/process/dir.go) now uses
[`fileio.ReadFile`](../../internal/fileio/open_windows.go), which also
shares delete access. The eight-caller tests passed even with the faulty
reader, so two Windows regressions hold delete access open explicitly.
[TestPublishedRecordsWithRenameHandle](../../internal/runner/publication_windows_test.go)
checks the recorded stop time and verdict with handles on `control/stop.json`
and `verdict.json`. [TestStopDuringRecordPublication](../../acceptance/process_publication_windows_test.go)
holds a handle on `request.json` and checks that the HTTP stop and final
record agree on the request time.

For failures returned to the writer itself, see the
[concurrent rename investigation](2027-01-windows-rename.md).
