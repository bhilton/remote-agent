# Repeating a command after damage to its request record

2026-12-21. Q67.1, PROC-2, REL-2, REL-4 and
[ADR 0027](../adr/0027-start-requests.md). At `16de2d0`, the same
command ran twice after the agent restarted with an unreadable
`request.json`. Restoring that file after startup still allowed a
second execution. Restoring it and restarting before the retry returned
the original process.

## Reproduction

The probe ran on macOS ARM64 with Go 1.27.5 and `CGO_ENABLED=0`. It used
a temporary Go test overlay in the [acceptance suite](../../acceptance/process_request_test.go).
Run each row independently in developer mode and with mutual TLS using
`bothModes`. Use disposable state. Altering retained requests on a real
target can cause the very operation under investigation to run again.

1. Start the agent with `mode.start(t, inConfigDir(dir))` in a fresh
   configuration directory. Keep a fresh marker path outside its state.
2. Use `startProcess` with `RequestID: "retained"` and
   `Argv: steps("mark:"+marks, "exit:4")`. Save the process ID. Wait
   for exit 4 and verify that the marker contains one `run` line.
3. Save the original bytes of `state/processes/<id>/request.json`.
   Stop the agent, apply the change in the table and start it again
   with the same configuration directory and credentials. For the
   no-restart row, change the file while the first agent is running.
   For each repair row, restore the saved bytes **before the only retry**.
4. Submit the identical request with `StartProcess` and
   `ProcessOptions{Wait: true}`. Record the HTTP result, compare the
   returned process ID with the first and count the marker lines.
   Waiting lets a duplicate finish writing its mark. Listing processes
   alone would miss a command whose records cannot be loaded.

## Observed results

Both transports gave the same results in all nine cases. A 200 returned
the original process. Every 201 returned a different process ID.

| Change | Retry | Total executions |
| --- | --- | ---: |
| Leave all records intact | 200 | 1 |
| Replace the request with a single `{` | 201 | 2 |
| Change only the request's `format` to 2 | 201 | 2 |
| Remove the request file, keeping its directory and journal | 201 | 2 |
| Omit only the `request_id` field from valid JSON | 201 | 2 |
| Replace the request with `{` without restarting | 500 `internal` | 1 |
| Start with `{`, then restore the request while the agent runs | 201 | 2 |
| Start with `{`, stop, restore the request and restart again | 200 | 1 |
| Append `{"format":2,"event":"extra"}` and a newline to `runner.ndjson` only | 500 `internal` | 1 |

The existing `TestStartIsSafeToRepeat` and `TestRetryWithUnreadableJournal`
also passed. They retain a readable request across restart. The probe
used a finished command and a simulated format change. It did not
exercise a live runner, a reboot or a real version rollback.

## Why the retry starts another command

[Recovery](../../internal/tracker/tracker.go) reserves each request ID
before reading the journal. A journal error therefore leaves the ID
reserved. A request read error skips that reservation. A missing request
looks like an interrupted creation because [the store](../../internal/process/store.go)
writes the request last. A missing ID looks like an anonymous request
because the writer omits empty IDs.

[Start](../../internal/tracker/start.go) rereads the request only for an
ID already in the index. That explains both the refusal before restart
and the duplicate after an in-place repair. If a duplicate has already
run, restoring the first request can leave two directories claiming the
same ID. Recovery currently keeps the last mapping it reads. The result
of the repair experiment applies only before a duplicate has run.
