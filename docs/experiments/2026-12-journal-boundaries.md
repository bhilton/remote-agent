# A partial journal append can hide a later outcome

At `a6a3fd1` on macOS, a failed append to `runner.ndjson` could prevent
a subsequent successfully flushed exit event from reaching a controller.
The probes used disposable state and Go overlays.

## Short write with the production journal

In an isolated test process, create a request and open its journal.
Ignore SIGXFSZ and temporarily lower only the process's soft file size
limit to 14 bytes. Append a start event and restore the limit. Append an
exit event with code 6 on the same handle.

The first append returned a file size error after writing 14 bytes.
The second append and sync succeeded. The journal contained the prefix
`{"format":2,"e` immediately followed by the full exit object and a
newline. Loading the process returned `accepted` with no outcome.

## Boundaries

Seed a fresh journal with each possible prefix of a serialized event
including its newline, then append an exit with code 0. For the examples
tested, every nonempty short prefix hid the exit from both `readEvents`
and `Load` (92 of 92 start prefixes, 82 of 82 stopping prefixes and 62 of
62 killed prefixes). Both the zero-byte and full-line controls retained
the exit. A complete JSON object missing only its newline still hid it.

## Controller impact

A temporary build injected a short-write error after writing a specified
part of the start line. A separate marker confirmed a successful sync of
the final event. All commands printed `ran` and exited 6. The public Go
client waited for completion, then read the process again after restarting
the unmodified agent on the same state.

| Start bytes written | API result before and after restart |
| --- | --- |
| Normal unmodified build | Exited 6 |
| None | Exited 6 |
| First 14 bytes | Interrupted, runner lost, no exit code |
| All except newline | Interrupted, runner lost, no exit code |
| Complete line including newline, followed by injected error | Exited 6 |

## Cause at the tested revision

The runner kept supervising after a nonterminal append failed. Without
a newline the reader saw a single malformed line and skipped both
events. Once the runner released its lock the tracker found no final event
and recorded an interruption verdict. The incomplete-line test covered
a cut at EOF without a subsequent append.

## Verification

With [boundary tracking](../adr/0004-evidence-is-best-effort-on-disk.md)
on the same open handle, the real 14-byte short write left the fragment
on disk and the subsequent exit was readable. The
[writer](../../internal/process/journal.go) prefixes the next event with
`!\n` in the same write. The `!` invalidates even a complete object
missing only its newline. The newline separates the next event.
Only the original writer tracks the fragment. The runner never reopens
a damaged journal to continue appending.

The controller probe repeated all five cases with exit codes 0 and 6.
For these runs a temporary file wrapper returned the actual byte count
and the injected error to the writer. All ten cases preserved the exit
code through wait, lookup and agent restart. Output survived and no
interruption verdict appeared. Across 100 ordinary exit appends,
`testing.AllocsPerRun` reported three allocations per append both at
`a6a3fd1` and with the fix.

In the [journal tests](../../internal/process/journal_test.go),
`TestJournalWriteBoundaries` exercises each cut on the same writer,
including a second failure during recovery. `TestJournalUnterminatedStart`
shows why metadata visible before the next append can disappear once
the writer isolates an unterminated object. `TestJournalSyncError`
checks that a failed sync after a complete line leaves the boundary
intact. A visible exit can precede sync and gives no guarantee of
survival across power loss.

On Linux, [`TestRecoveryAfterJournalWriteError`](../../internal/process/retention_linux_test.go)
checks that a reader can recover the exit while the damaged journal
cannot authorize release or termination of a populated cgroup
([ADR 0052](../adr/0052-linux-cgroup-recovery.md)).
