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
underscores or hyphens, `bytes_to_write` from 1 byte through 8 MiB and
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

[Run the example through an agent](../examples/workload/README.md#run-through-an-agent)
to see how a synchronous Python call can supervise an independent
executor. The agent runs a command and transfers files. The framework
understands the events, decides when to stop work and evaluates the result.

1. **Prepare the attempt.** The caller verifies the device assignment,
   wheel pin, launch account, privileges and backing storage. Keep the
   assignment stable. [`run_remote`](../examples/workload/remote.py)
   checks the agent version, boot mode, containment, instance ID and
   [readiness flags](operations.md#verify-from-the-controller). It selects
   a native executor from the supplied OS and architecture inventory.
   Use a literal absolute remote root without wildcards or traversal.
   The example reserves a fresh local evidence directory and an exclusive
   remote attempt directory, then uploads the description and executable.
   Only the executor creates the remote `output` child.
2. **Choose when to observe.** Without a callback, submit directly and
   collect after exit. With `on_event`, open a follow for the exact
   `output/events.jsonl` path before it exists. Allow up to
   `evidence_seconds` (default 30) for this step. If it fails, the example
   raises before submission. Staged files can remain.
3. **Supervise once.** The controller starts a monotonic execution budget
   just before submission. It sends a fresh request ID bound to the
   inspected instance. The runner applies the same timeout from command
   start as a separate safeguard. A quiet stream cannot establish that
   an operation timed out.
4. **Reconcile expiry.** A blocking network call runs off the deadline
   path. At expiry, request a stop if the process ID is known or arrives
   during `reconciliation_seconds` (default 10). Require a finished
   snapshot, including when the stop response supplies it. A lost reply
   can leave work running. The example never resubmits. If completion
   remains unknown, preserve the last observation for external recovery.
5. **Recheck cgroup cleanup.** If the first finished snapshot reports
   unconfirmed cleanup, read the process by ID for up to
   `reconciliation_seconds`. Start that budget when the framework first
   observes completion or reaches the execution deadline, whichever comes
   first. Retry only unconfirmed cleanup and transient transport failures.
   Check the process ID, request ID, arguments, timeout, finished outcome
   and exit code before accepting a reply. Ignore replies at or after the
   cutoff. Keep the first snapshot in `result.process` and report the
   effective status in `result.cleanup`. Keep the first stop seen on that
   snapshot or a timely matching read in `result.observed_stop`, even if
   cleanup remains unconfirmed.
6. **Collect and evaluate.** After confirmed completion, allow a separate
   `evidence_seconds` budget for events and the fixed artifact. Read from
   the beginning or drain from the live observer's last saved cursor.
   Require one event file, contiguous offsets and normal exhaustion.
   Publish the size-bounded artifact only after clean transfer completion.
   [Interpret the result](../examples/workload/README.md#interpret-results)
   before removing any evidence or process history.

`success` requires a finished, ordinary zero exit, no supervision error
or controller expiry, a passing workload verdict and complete evidence.
Unconfirmed cleanup prevents success. For cgroup containment the example
requires `result.cleanup == "confirmed"`. A live observation
error or incomplete callback delivery also prevents success.

A recorded stop request can arrive after natural exit. The event example
evaluates completed work, so that request alone does not invalidate a
pass. A `stopped` outcome still fails even with exit zero. Check
`result.observed_stop` separately when deciding whether to continue.
The [reference controller](workload-reference.md) rejects a phase with
an observed stop. Neither policy rules out a request still in flight at
the last read. See [Q103](adr/0055-workload-example.md#stops-during-cleanup-q103).

**Unknown submission.** A blocked start can still reach the agent after
both controller budgets expire. The agent's execution timeout applies
when the command starts. On the verified target, use the saved request ID
to [observe without replay](api.md#recover-a-lost-reply). Keep the original
deadline verdict even if a later lookup shows exit zero. A lookup miss
leaves the assignment [unresolved](operations.md#before-you-repair-or-retry).

**Worker loss.** The example generates the request ID internally and returns
it in the result. A killed worker may never report it. Its cursor also lives
only in memory. For a framework that must survive worker loss,
[save the request before submission](../python/README.md#preserve-command-identity)
and [commit events with their cursor](../python/README.md#collect-application-logs)
outside the worker. A cursor cannot establish that a callback took effect.

### Live evidence collection

Use a fresh append-only file per attempt with a single writer. Keep it
until collection is confirmed. Flush for timely observation. If recovery
after power loss matters, define when to sync to storage as well. While
subscribed the agent polls locally every 250 ms. This interval gives no
delivery deadline. See [file following](adr/0033-following-files.md) for
the limits of detection.

The observer can reconnect during the same invocation. It transfers
ownership of the event file from live observation to the final pass
before writing more bytes. Preserve partial lines across both boundaries.
A refused cursor ends collection without a reset. The collector validates
the attempt, sequence and operation order as records arrive. An invalid
record stops typed delivery. The final pass can still save contiguous
bytes for evaluation, so a bad measurement cannot hide a corrupt artifact.

If you only need a final verdict, a result file collected after exit may
suffice. If the executor can reserve [stdout](../python/README.md#follow-live-output)
for events, keep stderr separate and redirect child output. The example
uses a separate file so ordinary console output stays available to people.

### Framework callbacks

With `on_event`, one worker thread delivers validated `WorkloadEvent`
objects in sequence. The phase depends on when the reader receives the
line's terminating newline.

| Phase | Meaning |
| --- | --- |
| `live` | Completed during following, including after reconnect. Delivery may already be stale. |
| `final` | Completed during final collection, even if the line started earlier. Use it for results only. |

Keep callback I/O bounded. Never wait for `run_remote()` to return from
inside the callback. The controller collects evidence before joining the
callback worker, but a hung callback can block return indefinitely. Allow
for preparation, execution, reconciliation, collection and callback
completion in an outer watchdog. Killing a worker can leave side effects
unknown. The [stalled evidence trial](experiments/2027-01-stalled-evidence.md)
shows how to keep supervision in the parent and verify which worker
the watchdog actually reaps.

When enabled, `callbacks.complete` means the callback returned
successfully for every offered event. Check `last_delivered_sequence` and
`error` on that result. An exception or full queue ends delivery without
retry. Check `live_error` and `evidence_complete` separately. Use attempt
and sequence IDs to reconcile effects after interruption. A `live` label
alone never authorizes a [planned disconnect](#planned-disconnects).

### Qualification against a real agent

The recovery cases keep one Python controller alive. A relay drops a
connection partway through a measurement. The observer must complete it
live after reconnecting, then finish another split record during the
final pass. In the restart case, a helper writes the measurement while
the agent is down.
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
| Delayed first submission | Preserve the request ID and expired deadline when the process is unknown. After an initial lookup miss, recover the single late execution using reads alone. |
| Executor crash | Preserve the abnormal process outcome and identify the missing terminal record. |
| Incomplete evidence | Detect a sequence gap or partial final line even when the process exits successfully. |

The [evidence recovery trial](experiments/2027-01-evidence-recovery.md)
combines a split event with a separate rotating diagnostic log. It
also checks what callback delivery and a final read can establish
when a live follower misses files.

The [failure cases](../examples/workload/installed_failures.py) run
against the same agent. A tracked launcher waits for the submitting
client to close, runs the native executor and forwards its exit code.
A fresh client collects the timeout records after the executor exits.
For the controller deadline, advance only the supervisor's clock after
live progress and a process lookup. Check the stored client stop reason
because the agent also has a timer.

For the delayed submission, hold the first public `start()` call before
sending it. Let supervision and reconciliation expire. Check that no
matching record or marker exists, then release that same call. Ignore its
reply for recovery. Scan every unfiltered page for the saved request
ID, wait on the unique match and verify one marker, a zero exit and no
stop. The original result remains indeterminate. The
[split-body probe](experiments/2026-12-workload-supervision.md#a-start-still-in-flight)
exercises the corresponding delay during HTTP delivery.

For abnormal termination, check the exact exit code and the missing
terminal event independently. For exit zero, change only the terminal
sequence number or omit only the final newline. This isolates each
validation rule while keeping the artifact and JSON valid. For exit
one, a recorded operation timeout still establishes failure when the
terminal event is missing.

## Planned disconnects

A display test might hibernate the device while its controller monitors
health. Ordinary progress events and subprocesses proceed asynchronously.
For an intentional outage, the workload must first receive a matching
grant. Otherwise the device can disappear before the controller sees
the request. This is [framework policy](adr/0056-expected-disconnects.md).
The agent transports the event and marker files.

The parent coordinates all tasks sharing the device. The task controller
monitors its health. Here the workload receives a grant but the controller
loses the write reply. Recovery is verified later.

```mermaid
sequenceDiagram
    participant W as Workload
    participant C as Controller
    participant P as Parent
    W->>C: Request transition
    C->>P: Request reservation
    P->>P: Check and reserve
    P-->>C: New tasks blocked
    C->>C: Recheck live request
    C->>C: Start outage allowance
    C-->>W: Publish marker
    par Workload checks marker
        W->>W: Act once if timely
    and Controller loses write reply
        C->>P: Keep reservation
    end
    C->>C: Resume monitoring
    C->>P: Report verified recovery
    P->>P: Release reservation
```

The workload supplies a unique transition ID, kind and maximum outage
duration. Deny without queuing if eligibility is uncertain, a sibling is active or
the entire allowance cannot fit within the remaining task budget. Check
and reserve in one scheduling decision. Keep network I/O outside that
decision. Recheck that the request is still pending before granting it.
Neither reconciliation nor final collection can authorize a transition.

Create a private `control/` directory inside the fresh attempt directory
before requesting a transition. Publish an empty marker there with
`client.files.write(path, b"")`, for example `control/transition-003.ack`. Derive the
name from the validated transition ID. Never accept an event-supplied
path. The marker assumes cooperating participants on a trusted device.
The workload bounds its own wait without comparing clocks across machines.
On denial or expiry, fail the operation and ignore late markers.

**A lost write reply can mean the grant arrived.** A blocked write or
worker loss cannot revoke an in-flight grant. The allowance includes
delivery time and never extends the overall deadline. Replayed events
cannot renew it. Resume ordinary health monitoring on verified return
or at expiry, whichever comes first. The parent keeps new work blocked
until recovery is verified or the device is withdrawn.

Match recovery to the reserved attempt and transition. Verify assignment,
environment, pinned version, readiness and transition evidence. Reconcile
the original process by ID. A reconnect or new agent instance alone
cannot establish a power transition.

- **Sleep or hibernation** requires the same boot ID and independent
  evidence of the transition. Network loss alone can leave the boot unchanged.
- **Reboot** requires a different boot ID. Preserve the original outcome.
  Authorize any continuation as new work on the newly inspected instance.

### What the example tests

The ordinary executor emits no transition request. The
[installed-wheel fixture](../examples/workload/installed.py) supplies a
separate hibernation request during a progress callback. The example
[parent coordinator](../examples/workload/disconnect.py) makes one decision
per attempt and starts the allowance before a real marker write. A helper
waits for the marker. The fixture simulates the missed health check and
transition evidence, then checks the real agent and process record.
The device stays online. This exercises coordination without testing
power changes or clock behavior during suspension.
