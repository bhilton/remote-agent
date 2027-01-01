# Recovering evidence across a broken log stream

2027-01-01 UTC · PROC-3, LOG-1, LOG-2, LOG-3, LOG-4

**Keep separate results for live coverage, final bytes and callback
delivery.** Every command exited zero and every independent final read
matched the fixture. Six of eight attempts still had a reported gap in
at least one log stream. A callback failure left the same delivery
record whether or not the callback had already written its marker.

## What the controller saw

Each row ran once on hosted Ubuntu 24.04 and once on Windows Server
2022, both x86-64. The two file sets used separate follow requests.
The archive column describes the old file's location after rotation.
Counts compare the broad live glob with fresh, smaller requests after exit.

| Index | Archive | Old bytes available through resume | Files live / final | Reported gaps |
| --- | --- | ---: | ---: | --- |
| 0 | Same directory | 9 of 9 | 256 / 256 | None |
| 1 | Unmatched subdirectory | 6 of 9 | 256 / 256 | Lost identity |
| 2 | Same directory | 9 of 9 | 256 / 257 | Capacity |
| 3 | Unmatched subdirectory | 6 of 9 | 256 / 257 | Both |

A loopback relay cut **two established mutual TLS connections** after
the controller saved complete batches ending inside application records.
The fixture waited for the transport failure before writing more.
The cut tested partial application lines at cursor boundaries. No
protocol frame was deliberately split. The controller and agent stayed alive.

### Event file and callback effects

The [observer](../../examples/workload/observer.py) retained four JSON
lines plus 24 bytes of the measurement. It reconnected, completed that
measurement live and retained 12 bytes of record six. The controller
then stopped live observation. A drain after exit completed records six
through eight. The saved bytes at each boundary matched the
[fixture](../../examples/workload/testdata/success.jsonl). The eight
lines occupied 986 bytes on Ubuntu and 994 on Windows, consistent with
LF and CRLF checkouts. The final file also matched a cursorless collection.
The probe checked ordered sequences, phases and payloads.

Two [delivery workers](../../examples/workload/callbacks.py) received
the same offers from that observer. Both attempted sequences 1 through
4 once, raised the same exception on 4 and reported 3 as the last
successful sequence. One failed before its write and the other after.
Only the latter marker existed. The observer could still finish all
eight records. A committed cursor cannot settle an external effect.
Use the attempt and sequence to reconcile it before replay.

### Rotating diagnostics and capacity

The first six bytes of the diagnostic file ended inside a UTF-8
character. During the outage the fixture appended the remaining three
bytes, moved the file and created a replacement. The controller resumed
with the original path and cursor.

- In the same directory the old identity resumed at six and drained to
  nine with `LogRotated`. The replacement began at zero under a different
  response-local file number. Both were announced under the original
  name. Keep partial lines by identity so bytes from the replacement
  cannot complete the old line.
- Outside the search scope the controller received `LogLost` at six and
  only the replacement from zero. A fresh request for the known archive
  recovered the old file. This depends on knowing where to look and
  keeping the archive readable.
- A separate directory held 256 or 257 distinct files before following
  began. At 257 the first batch contained a pathless `LogError` about
  the limit. The warning occurred once through the first quiet batch.
  Three independent requests for `0*.log`, `1*.log` and `2*.log` recovered
  every numbered file. The missing file was `256.log` in these runs.
  Discover omissions by comparing inventories because the warning names
  no file. Each live file matched its final bytes. The
  [collector](../../examples/controller/evidence.py) retained each gap
  even after those reads succeeded.

### Output still unread at exit

The live stdout reader saved seven bytes and closed. The fixture wrote
another 2 MiB before exiting. Resuming at seven and reading from zero
independently produced the same 2,097,159 bytes after reconstruction.
Keep the actual saved length for the next read. Process completion
alone says nothing about how much the controller has consumed.

## Scope and reproduction

Use the [probe] and [relay] with the [workflow] at the revision recorded
in both [run] artifacts. Each `rows.jsonl` contains the four indices above.
The agent and Go executor came from `852c574`. The installed client was
`v0.1.69` on Python 3.14. The fixture ran the unchanged
[concurrent plugin](../../examples/workload/reference/plugin.py) with
the SDK and `workload exec` before allowing a successful exit. The
fixture supplied the events and logs. Local markers coordinated the
test. It bypassed preparation and did not restart the controller.

This is a retained-file experiment. It cannot establish recovery of
a file created and removed between polls, a deleted archive or bytes
overwritten before collection. See [ADR 0033](../adr/0033-following-files.md)
for the discovery and continuity limits.

[run]: https://github.com/bhilton/remote-agent/actions/runs/53210756737
[probe]: https://github.com/bhilton/remote-agent/blob/c97ee050f12e2e7ec5db05292fd9f82389e314d6/recovery.py
[relay]: https://github.com/bhilton/remote-agent/blob/c97ee050f12e2e7ec5db05292fd9f82389e314d6/relay.py
[workflow]: https://github.com/bhilton/remote-agent/blob/c97ee050f12e2e7ec5db05292fd9f82389e314d6/.github/workflows/evidence.yml
