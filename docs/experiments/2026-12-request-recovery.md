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
At `16de2d0`, format 2 simulated an unsupported format in `request.json`
and `runner.ndjson`. Both files now use format 2.
To reproduce at that revision, run each row independently in developer
mode and with mutual TLS using `bothModes`. Use disposable state.
Altering retained requests on a real target can cause the operation
under investigation to run again.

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

At `16de2d0`, recovery reserved each request ID before reading the
journal. A journal error left the reservation intact. A request read
error skipped it. A missing request looked like an interrupted creation
because the store wrote the request last. A missing ID looked anonymous
because the writer omitted empty IDs.

The agent reread the request on retry only for an indexed ID. That
explains both the refusal before restart and the duplicate after an
in-place repair. Repair after a duplicate could leave two directories
claiming one ID. At that revision the last mapping read won. Both
repair rows preceded any duplicate.

## Current recovery

Under [ADR 0027](../adr/0027-start-requests.md), the
[store](../../internal/process/store.go) publishes a prepared directory
by rename. A missing published request indicates damage.
[Format 2](../../internal/process/records.go) requires an explicit
`request_id` string, empty for anonymous work. Unresolved identities
block all new starts until repair and a complete startup rebuild.
New starts and claims on duplicate IDs receive 503 `request_index_incomplete`.
[`TestDuplicateRecovery`](../../internal/tracker/recovery_test.go)
checks protection of every claimant.

[`TestIncompleteRequestRecovery`](../../acceptance/process_recovery_test.go)
checks both transports. With a request missing at startup, the agent
recovers an unrelated live repeat and refuses new work even after the
file is restored. After restart the original retry returns the first
process with one marker line. The retry retains its original
`expected_instance_id`. [Start](../../internal/tracker/start.go) resolves
unambiguous repeats and conflicts, then checks index completeness before
checking the serving instance for new work
([ADR 0053](../adr/0053-serving-instance-identity.md)).
