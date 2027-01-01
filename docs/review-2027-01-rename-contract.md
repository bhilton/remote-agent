# Who can replace the same file?

2027-01-01 UTC · Reviewed `e38d8b5` · PROC-2, PROC-5, CONN-4, REL-1, OPS-6, FILE-1

**Recommendation for [Q102](design.md#decisions-needed): keep writer
coordination with the owner of each record.** No cooperating production
path requires eight writers to replace the same state file successfully.
Keep distinct temporary files and the Windows retry loop. Avoid adding
a shared lock registry. This review proposes a narrower internal promise
and a test change. It leaves the code, tests and public API unchanged.

The [matched trial](experiments/2027-01-matched-rename.md) found 75
failures in 38,400 competing durable writes. Both lock scopes avoided
those failures, but a writer waited up to 10.49 seconds for a mutex.
The probe gave each destination a lock in advance. A production
implementation would also need to handle aliases, lock lifetime and
other processes outside its scope.

## State ownership

Assume a [private local state directory](operations.md) with working
locks, participating versions and a separate workload workspace.
[ADR 0049](adr/0049-state-ownership.md) excludes overlapping serving
agents even during shutdown. A replacement can coexist with surviving
runners. Trusted clients can modify files with the agent's rights.
These ownership rules rely on cooperation.

| Destination | Who publishes and how competing work is handled |
| --- | --- |
| `agent/listen.json` | The [serving agent](../internal/agent/agent.go) publishes once under the agent lock. It can replace a stale file. Publication failure fails startup. |
| Script, `request.json`, process directory | [Start](../internal/tracker/start.go) holds `Tracker.mu` through ID allocation and [creation](../internal/process/store.go). One owner prepares the files in a private staging directory and publishes the directory before launch. A known request ID takes the repeat path. |
| `control/stop.json` | Concurrent clients can read the process together. [The tracker](../internal/tracker/stop.go) holds `stopMu` across the [check and write](../internal/process/dir.go). The first request stands. Serializing only the last rename would let a second writer overwrite the first time. A failed publication cannot confirm a stop. |
| `verdict.json` | [Launch failure and reaping](../internal/tracker/start.go) retain tracker ownership until the verdict attempt ends. Either the runner never started or the agent waited for it to exit. For an unowned record, [settlement](../internal/tracker/settle.go) takes the runner lock and rereads before writing. A later reader sees a completed verdict or can retry a failed settlement. |
| `<id>.removing` | Explicit removal and expiry use [withdrawal](../internal/tracker/stop.go) under `Tracker.mu`. A failed directory rename keeps the request ID reserved. After success the agent can free the ID before physical cleanup. |

The [runner](../internal/runner/runner.go) checks for an existing verdict
and appends its outcome to `runner.ndjson`, a separate file. Its lock
rules and the limits on fallback are in [ADR 0029](adr/0029-runner-lock-and-control-files.md).
The agent's reaper relies on ownership and exit, so a claim that every
verdict writer takes the runner lock would be too strong.

A late write can race withdrawal of its parent. The
[durable writer](../internal/state/listen.go) requires an existing parent
and the stop writer creates only the control directory. A per-file mutex
would not protect the lifetime of the directory. Keep the
[late-write tests](../internal/process/publication_test.go).
Likewise, [an open destination](experiments/2027-01-windows-rename.md#isolated-writers-and-held-readers)
can block one writer without any second writer.

## Uploads can overlap

[ADR 0032](adr/0032-file-access.md) assigns the destination and link
chain to the caller. The [HTTP contract](../api/openapi.yaml) allows an
identical retry while the caller controls the destination. The
[example controller](../examples/controller/transfers.py) can resend the
whole upload after transient loss. Loss of a reply does not establish
that the first handler has stopped. A retry can therefore overlap even
without independent writers.

[Upload](../internal/files/content.go) checks existence before reading
the body, hashes and flushes a separate temporary file, renames it and
then reads metadata at the path. The [handler](../internal/server/files.go)
chooses 201 or 200 from the initial check. A rename lock cannot make
those observations one transaction. A successful checksum describes
the submitted bytes. It cannot reserve the path against a later writer.
Keep the destination under control across retries. A checksum read
cannot exclude an earlier PUT still in flight.

### Handler check

A disposable Go test overlay on macOS exercised the actual handler
through [the server fixture](../internal/server/processes_test.go)
with race detection. Each case started with an absent path and two
identical PUTs of `hello` with default options.

| Ordering | Responses in completion order | Repetitions |
| --- | --- | ---: |
| First request finishes before starting the second | 201, 200 | 20 |
| First handler reads the bytes but waits for EOF. Second finishes first. | 201, 201 | 20 |

To repeat the overlap, pass an `io.PipeReader` as the first request body
to `httptest.NewRequest`. Run the handler in a goroutine. Wait for the
pipe writer to return from writing all five bytes, check that the
destination is still absent, then complete the second PUT before
closing the pipe writer. Verify each reply's path, size and digest,
read the complete bytes after each return and check that only the
destination remains. All checks passed. This forced ordering isolates
the status calculation. It does not reproduce a transport failure or
establish a required status sequence for overlapping requests.

## Proposed test contract

The [helper comment](../internal/state/listen.go) promises success for
simultaneous replacements. The [eight-writer test](../internal/state/listen_test.go)
cites competing stop and settlement writers. The ownership rules above
exclude those examples. The [original collision](review-2026-12-after-m3.md)
involved writers sharing one temporary name. A unique staging name
addresses that failure, but cannot force Windows to accept a rename.

If Q102 is accepted, make the following changes together.

1. Document that callers coordinate conflicting updates. Preserve
   complete publication on successful rename, flushing for durable
   records, error propagation and best-effort temporary cleanup.
2. Test the collision directly. Stage multiple payloads for one path
   before publishing any of them. Verify distinct temporary files and
   intact bytes, then publish in sequence and check cleanup. Confirm
   that using a PID alone fails the test. Keep the competing rename
   stress case available as a diagnostic. Do not turn arbitrary access
   denials into passing assertions.
3. Keep the [concurrent tracker](../internal/tracker/stop_test.go) and
   [HTTP stop](../acceptance/process_stop_test.go) cases requiring one
   recorded request time. On Windows, exercise a held destination,
   preserved old bytes, temporary cleanup and success after release.
   Revisit locking only with a supported conflicting writer and a
   requirement that existing coordination cannot meet.

Targeted Go race tests passed locally for state publication, process
creation and withdrawal, stop and verdict handling, file writes and
server responses. The acceptance cases covered exclusive state
ownership, simultaneous stops, a stop after agent restart and file
replacement. Windows timing and denial evidence comes from the linked
hosted trials.
