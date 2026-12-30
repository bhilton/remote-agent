# Returning workload events to a test framework

This is integration guidance for [asynchronous supervision](adr/0054-python-client.md#asynchronous-supervision)
and LOG-1 through LOG-4. The framework owns the event format and recovery
policy. The agent transports bytes.

## Local workload example

[Run the example](../examples/workload/README.md) locally with the
standalone Go executor and Python framework (Q87.5a.1, [ADR 0055](adr/0055-workload-example.md)).
The [controller example](../examples/controller/README.md) exercises the
agent contract. Here the framework evaluates one attempt's evidence.

### Example format

The UTF-8 JSON description is at most 1 MiB and has exactly three
unique fields. Supply an ASCII `attempt_id` of 1–64 letters, digits,
underscores or hyphens, `bytes_to_write` from 1 through 8 MiB and
`operation_timeout_seconds` from 1 through 300. Both numbers are integers.
The executor takes `--workload` and `--output-dir` and creates a new
output directory. Use a trusted parent. Never reuse a previous attempt.

Each line in `events.jsonl` is a UTF-8 object terminated by LF. Require
`version` 1, the expected `attempt_id`, integer `sequence` starting at 1
and increasing by one, `type` and an object `payload`. Limit each line
including LF to 16 KiB and all events to 1 MiB. Buffer bytes through LF
before decoding. The example uses this fixed order.

| Event | Payload |
|---|---|
| `operation_started` | `operation` is `write` |
| `progress` | `operation` is `write`, increasing `completed_bytes` up to `total_bytes`, which equals the requested size |
| `operation_finished` | `operation` is `write`, `status` is `passed` |
| `operation_started` | `operation` is `verify` |
| `measurement` | `bytes` and lowercase hexadecimal `sha256` of the file read back |
| `artifact` | `name` is `data.bin` |
| `operation_finished` | `operation` is `verify`, `status` is `passed` |
| `workload_finished` | `status` is `passed` |

Generate byte `i % 256` at zero-based offset `i`. Report progress after
each 1 MiB chunk including any final partial chunk. Pause 200 ms between
chunks so observers have opportunities to see progress. A successful
write reaches the requested size. Either operation can instead finish
with `failed` or `timed_out`, followed immediately by a matching terminal
status. Failure can follow any completed chunk, even the last. Only a
successful verification reports the measurement and artifact. A failed
attempt need not produce an artifact. Check deadlines
between chunks and after final I/O including close. Filesystem calls can
block. A crash or event write failure may prevent terminal reporting.

The executor exits 0 on success, 1 on reported failure or timeout and
2 on usage or infrastructure failure. The framework reports the actual
exit code, `workload_verdict` and `evidence_complete`. Require exactly
one terminal record at the end, consistent outcomes and independent
verification of the size and deterministic contents of the fixed path
`artifacts/data.bin` against the description and measurement. Never use
an event as a path. A fully observed explicit failure can have complete
evidence. A known failure remains `failed` if later evidence is missing.
An incorrect artifact fails verification. Missing or inconsistent evidence
without a conclusive failure gives `indeterminate`. Only a complete,
verified success with exit code 0 gives `passed`.

Refuse existing output before launch. Never evaluate files after exit 2
because creation of the directory may have failed. Treat an operation
failure or timeout as conclusive even if the terminal line is lost. A
matching terminal and exit 1 make that failure complete. Missing data,
a measurement mismatch alone or an abnormal exit after a reported pass
give incomplete, indeterminate results. Observed incorrect file contents
give a failed verdict with incomplete evidence.

## Remote execution

Use a stable, independently assigned target and trusted directories.
Before remote writes, require an exact agent version, expected boot mode
and containment, a serving instance ID and affirmative request index,
containment availability and cleanup readiness. Select a binary from
an explicit OS and architecture inventory. Use absolute target paths
without glob syntax. Reserve a new local evidence directory and an
exclusive remote attempt parent. Never adopt an existing directory or
one whose creation was uncertain. Only the executor creates its output
child. Upload the validated description and native executable.

Start the monotonic execution budget before submission. Submit once
with a fresh request ID bound to the inspected instance. Preserve that
identity when a response is lost. Without a process ID, report
uncertainty to the caller. Never submit again on expiry. Keep
blocking network calls off the deadline path. At expiry request a stop
if the process ID is known or becomes known during bounded reconciliation.
Acceptance of a stop request does not prove termination. Require a
finished process snapshot, including when the stop call itself returns
one. Report unresolved work for external recovery. An agent timeout
is an additional safeguard when
the controller disappears.

After confirmed completion, give evidence its own collection budget.
Use `logs.collect` on the exact event path. Resume at the last saved
cursor if following live, otherwise start at the beginning.
Require one file at contiguous offsets and normal stream exhaustion.
Preserve complete records even if a later batch is lost. Only the
caller publishes evidence so late results cannot change it. Read the fixed
artifact only within the size bound and publish it locally only after
clean transfer completion. An interrupted download leaves incomplete
evidence. A confirmed incorrect file is a failure.

Preserve the process outcome, optional exit code, cleanup status and
controller deadline separately from the workload verdict. Overall success
requires an ordinary zero exit, no controller expiry, a passed verdict
and complete evidence. Unconfirmed cleanup prevents success. Require
confirmed cleanup for a cgroup command with the default child policy. Retain
attempt files and the process record for the caller to manage.

### Live evidence collection

The installed-wheel test opens a follow request for a missing file.
After the observer saves part of a measurement, a TCP relay drops
the connection. The observer resumes from its cursor and completes
the measurement live. It then stops following partway through another
record and drains the remaining bytes. One writer handles both phases.
A record split at the handoff is final if its newline
arrives in the drain. A recovered cursor preserves byte position within
this run. It cannot recover a controller that has lost its local state.

The collector checks the attempt, sequence and valid operation order
as records arrive. An invalid record stops typed delivery. The collector
can still save contiguous bytes during the drain so a wrong measurement
cannot hide a corrupt artifact. A refused cursor ends collection without
a retry or reset. Final evaluation preserves confirmed failures even
when the evidence is incomplete.

### Framework callbacks

Pass `on_event` to `run_remote()` to receive each validated
`WorkloadEvent` in sequence, including records completed during final
collection. Omit it for final collection alone. The installed-wheel
example uses the same client for supervision and a live marker write.

The callback runs on one worker thread. Bound its I/O and never wait
for `run_remote()` to return from inside it. The controller collects
evidence before waiting for the worker, but a hung callback can prevent
return indefinitely. Allow time in the outer task watchdog for execution,
reconciliation, collection and callback completion. Killing the worker
process can leave callback effects unknown.

When enabled, `callbacks.complete` means the callback returned
successfully for every offered event. Check `evidence_complete` separately
for missing records or artifacts. The callback result also reports
the last successfully delivered sequence and any error. A callback
exception or a full queue ends delivery without retry. Check
`live_error` separately. Either failure prevents overall success even
if final evidence proves the workload passed. A queued live event
can be stale by delivery time.
See [planned disconnects](#planned-disconnects) before using events
to authorize actions.

Build the target executor separately from the wheel. Only the controller needs Python and client credentials.

### One run

1. The Python framework reads a sample workload description and registers
   a typed event callback. For example, it displays progress as the executor
   writes test data, then checks a reported byte count against the expected
   count and the collected artifact.
2. The Python controller uses only public APIs from the same installed
   wheel as the existing example. It inspects the agent, checks the pinned
   version, selects a Go binary for the reported OS and architecture and
   creates a fresh attempt directory. It uploads the binary with execute
   permission on Unix and the JSON workload description.
3. A dedicated reader follows the expected `events.jsonl` path before it
   exists. The controller starts the executor with an argument list bound
   to the inspected agent instance. The synchronous client leaves the
   controller free to wait, inspect or request a stop on another thread.
4. The Go executor accepts `--workload` and `--output-dir`. It uses only
   the standard library, runs a few fixed operations, checks local
   operation deadlines and writes artifacts. As the sole event writer it
   reports operation starts, progress, measurements and outcomes, then
   writes a terminal workload record and exits with a corresponding status.
   It needs no connection to the controller to make progress.
5. The controller applies the [file workflow](#suggested-file-workflow)
   below and delivers typed events to the framework. It enforces the
   overall deadline on its own clock. After process completion it stops
   the live reader before the final drain, then collects the artifacts.
   The framework reports process outcome, workload verdict and evidence
   completeness separately. A zero exit with missing evidence cannot
   establish a pass.

The event format belongs to the example. Test the Go writer and Python
decoder against the same JSON Lines fixtures and feed actual Go output
through the decoder. Keep the operations small enough to illustrate the
integration without introducing a workflow language or a new agent API.

### Qualification against a real agent

The recovery cases keep one Python controller alive. During agent
replacement a helper writes the measurement while the agent is down.
The controller verifies the new instance on the same boot and looks up
the original process before allowing it to finish. This requires live
recovery even when the final drain could retrieve all the same bytes.

| Scenario | Qualification criteria |
| --- | --- |
| Normal completion | The framework observes progress before exit and receives the final measurement and artifact. |
| Stream interruption | Disconnect partway through a record. Resume from the committed cursor and verify the assembled result has no gaps or duplicate measurements. |
| Agent restart | Restart only the agent. Look up the original process ID and resume following. Verify a single execution and ordered results. |
| Local timeout | The executor reports a timed-out operation even if the controller is disconnected. |
| Overall deadline | The controller can request a stop while following and observe the final process outcome independently. |
| Executor crash | Preserve the abnormal process outcome and identify the missing terminal record. |
| Incomplete evidence | Detect a sequence gap or partial final line even when the process exits successfully. |

The [failure cases](../examples/workload/installed_failures.py) run
against the same agent. A tracked launcher waits for the submitting
client to close, runs the native executor and forwards its exit code.
A fresh client collects the timeout records after the executor exits.
For the controller deadline, advance only the supervisor's clock after
live progress and a process lookup. Check the stored client stop reason
because the agent also has a timer.

For abnormal termination, check the exact exit code and the missing
terminal event independently. For exit zero, change only the terminal
sequence number or omit only the final newline. This isolates each
validation rule while keeping the artifact and JSON valid. For exit
one, a recorded operation timeout still establishes failure when the
terminal event is missing.

## Planned disconnects

Consider a display test that hibernates the device halfway through a run.
The framework needs to know when to allow a gap in health observations.
[ADR 0056](adr/0056-expected-disconnects.md) describes the coordination
policy. The write and verify executor above needs no grant.

The [installed-wheel test](../examples/workload/installed.py) uses a
separate request fixture to simulate hibernation at a known point in
a running helper. The live callback checks that the device is reserved
and the allowance has started before writing a real marker. The helper
waits for the marker before producing the remaining events. The test
injects a missed health observation and return evidence, then checks
the actual agent and process record. The device stays online throughout.
Ordinary progress events never request a transition.

```mermaid
sequenceDiagram
    participant W as Workload
    participant C as Task controller
    participant P as Parent
    W->>C: Request hibernation via event file
    C->>P: Check and reserve device
    alt Conflict or insufficient budget
        P-->>C: Deny
        C-->>W: Reject or let the request expire
    else Reserved
        P-->>C: Reservation confirmed
        C->>C: Register bounded outage
        C-->>W: Publish matching acknowledgment file
        W->>W: Hibernate and resume
        W->>C: Report transition evidence
        C->>C: Verify assignment, boot and process
        C->>P: Release on verified recovery
    end
```

For example, the controller can call `client.files.write(path, b"")`
to publish `control/transition-003.ack` under a fresh attempt directory
with an existing control directory. Use a fixed naming rule. Never use
an event-supplied path. The marker coordinates cooperating participants
on a trusted device. It provides no authentication.

Keep the callback off the supervision path. Check that the request is
still pending before granting it. Historical events recovered during a
final drain can inform the verdict but cannot authorize an operation.

## Choosing a stream

For progress and per-operation results, give each execution attempt a fresh
absolute path to an append-only file. Have one executor write it and keep it
until the controller confirms collection. This isolates events from child
output and ordinary diagnostics. If only the final result matters, collect
a result file after exit and skip live observation.

If the executor can dedicate captured stdout to events, keep stderr separate
and redirect child output. [Captured output](adr/0028-output-by-offset.md)
already has storage, byte-offset resume and a stream that ends after process
completion and final delivery. Collect it before process history expires.

For a separate file, the controller opens one [follow request](adr/0033-following-files.md)
for the exact path, even before creation. The agent checks locally every
250 ms while subscribed and sends the bytes over the open response.
This interval is not a delivery deadline. Measure write-to-callback latency
before adding a wake-up signal. A lost signal still requires catch-up from
storage. A separate live event channel also needs a way to reconcile live
and replayed events after a disconnect.

## Suggested file workflow

1. Write one UTF-8 JSON object per line with an attempt ID, increasing
   sequence number, event type and payload. Flush for timely visibility.
   If recovery after power loss matters, specify when writes must be
   synced to storage. Flushing a language buffer alone cannot guarantee it.
2. Save each complete follow group with its closing cursor. Resume from
   the last saved cursor after a disconnect. A line can span groups, so
   retain partial bytes with the checkpoint or rebuild them from saved data.
3. Deliver complete records to the framework through a callback or iterator.
   Use the attempt ID and sequence number to detect gaps and make replay
   safe. A cursor cannot establish whether a callback took effect.
4. Observe process completion independently. Once the writer has exited,
   finish collection with `once=true` from the last committed cursor.
   Check for a terminal record, sequence gaps, incomplete lines and file
   loss. Report process outcome and event completeness separately. A quiet
   stream cannot establish that an operation timed out.

The [example controller](../examples/controller/README.md#live-output-and-logs)
demonstrates live collection and independent recovery. The
[Python client plan](plan.md#supported-python-client) tracks qualification.
