# 0045. Exercise the HTTP contract with a standalone Python controller

- **Status:** accepted
- **Date:** 2026-12-13

## Context
The first controller speaks Python (ADR 0012). The Go client and the agent
can agree on something a second implementation cannot use. M6 needs a
workload that exposes those differences before deciding Q35.

## Decision
Run `examples/controller/controller.py` independently against an HTTPS
agent. Only the harness knows how to start the agent or provision tests.
Use Python 3.14 or later and a locked, non-package uv project. The
installed client (ADR 0054) uses synchronous urllib3 for connection
reuse, streaming and separate connect and read timeouts. Disable automatic
retries and redirects so only the operation can decide what is safe.

Use cryptography to parse every certificate in the supplied agent CA
bundle. Require complete PEM blocks separated only by whitespace, each
with CA basic constraints. Load those same validated bytes into a fresh
client SSL context without system roots. Require certificate verification,
including validity, and disable only hostname matching in both the context
and urllib3 (ADR 0008). Present the supplied client chain and unencrypted
key. A bad credential fails without prompting.

For OPS-8, `--inspect` uses the [Python client](0054-python-client.md)
to read `GET /v1/agent` once. Print the complete object, including
unknown fields. Require valid version, OS and architecture, valid
known observations and a nonempty string `instance_id`
([ADR 0053](0053-serving-instance-identity.md)).
Leave the decision about assignment, environment and readiness to the
orchestrator so it can inspect an agent that refuses new work.

For PROC-1, PROC-2, PROC-3, PROC-9 and PROC-12, both modes use the
installed client's process operations. Build one immutable `StartRequest`
before submission. Use `TransientTransportError` for communication outages
on typed calls. A local write failure never authorizes a network retry.
The example owns recovery budgets, cancellation, evidence and reporting.
Use the same client throughout the command, including live collection.

Submit an argument list
with a fresh request ID and separate capture. Require the orchestrator's
`--expected-instance-id` for commands and keep that value on every attempt.
A replacement cannot authorize a retry by supplying its own identity.
In the default mode, ask for
completion and inline output on start (ADR 0043). Once the process ID
is known, wait without inline output. If a wait reports completion,
retain the outcome before requesting the final prefixes by ID (Q86).
Wait 60 seconds at a time until finished. There is no overall command
deadline.

### Command recovery across agent restarts (REL-4)

Recover the interrupted operation on the same target with retained state.
A network break and an agent restart require the same requests. Probing
`/v1/agent` adds work and neither the start time nor the boot ID proves
machine identity (Q79). Authenticate new connections as usual (ADR 0041).
Report an interrupted process and its reason as returned, including
`reboot` or `runner_lost` (REL-2, ADR 0029). Never start a replacement.

In both modes, retry transient submission failures using the classification
and randomized backoff below. Send the identical body and request ID.
Omit the wait on retries so the agent can return the identity immediately.
In default mode keep the inline output option. Both 201 and 200 are
successes. Once the process ID is known, only use GET for recovery.
Validate the request ID, process ID and state. An unknown process is terminal.

**Unresolved submissions (Q99.3).** Report submission recovery only after
validating all three fields. Until then a lost response leaves execution
uncertain, even if a later attempt receives a definitive refusal. A known
admission refusal on the first attempt describes that attempt alone.
Classify it from the HTTP status and structured error code. A 404
after removal during a wait does not prove refusal. An invalid
success response, a server failure after possible acceptance or cancellation
during an outstanding submission also leaves the command outcome unknown.

Report the original request and expected instance IDs, the underlying
failure and any verified process ID on standard error. Warn when execution
is uncertain and direct the caller to reconcile the request before
authorizing new work. Leave standard output empty without a result.
Keep exit 2 for controller failure and 130 for local cancellation.
The orchestrator decides how to collect evidence and reconcile work.
The example never scans history, adopts a replacement instance or stops
the remote command automatically. A missing record cannot rule out a
previous execution ([ADR 0053](0053-serving-instance-identity.md)).

Limit submission retries separately. Start the monotonic budget on the
first transient failure. Start no retry at or after expiry. Accept a valid
reply from an outstanding attempt even after expiry because it resolves
the uncertainty. On exhaustion report the request ID and warn that the
command may have started. Include the transport failure in diagnostics.
Cancellation stops retries even during backoff. A single immediate replay
can miss the whole restart. Unlimited retries risk running stale work.
Even a finite budget cannot prevent duplicate execution if a record
disappears while the same instance serves (ADRs 0027 and 0030).
A replacement can recover a retained request. Its refusal to launch
new work leaves the outcome of earlier attempts uncertain (ADR 0053).

Default process waits use the same recovery policy as live lookups,
including an immediate lookup without waiting after failure. Keep
the known outcome even if subsequent collection fails. Resume each raw
output continuation at the number of bytes kept, including its inline
prefix. Reject malformed framing before retaining any bytes from that
response. Keep earlier evidence. A well-framed response ending short of
the greatest observed end can still supply partial evidence. Mark it
incomplete and do not retry it, even if it also disconnects. A child
may have appended output before a lost connection. Only additional
bytes written reset the outage timer. Keep
separate outage budgets for the wait and each stream. Retain both
prefixes before reading continuations sequentially to limit connections.
A permanent failure or exhausted recovery budget on one stream leaves
the other eligible for collection while results storage remains usable.
This also applies to a failed inline prefix. In default mode treat an
`InvalidOutput` as incomplete for that stream. Never assume a malformed observation
means an empty file. An unlimited outage on
the first stream can delay the second. Only network failures qualify for
retry, even if a local write raises a timeout.

### Default output after a wait (Q86)

A finished wait or recovery probe establishes the outcome. Record it
with both streams incomplete before asking for both prefixes in one GET
by ID. This saves small outputs in one response and preserves early
diagnostics from both streams before either continuation can stall.
Retry transient losses of this lookup under the read recovery policy.
On expiry report the original outcome and leave both streams incomplete.

A read failure on either file can fail the combined lookup (ADR 0043).
Only for HTTP 500 with error code `internal` received within the recovery
budget, look up the process again without output or waiting. The
error code is generic and the raw byte responses cannot confirm
identity. If this check succeeds, read each
stream separately from offset zero under its own recovery budget.
Retry transient losses of the check without repeating the prefix request.
Keep the same outage budget until a valid lookup confirms recovery.

For either lookup require the same process ID and request ID, finished
state, outcome and exit code. A failed check ends collection with both
streams incomplete. Never replace the original summary. For each stream
require the final retrieval to cover at least the size reported at
completion and any larger size learned on verification. A malformed
stream leaves the other eligible for collection.

### Results and cancellation

Reserve a new local results directory before submitting anything. An
existing directory may contain evidence from another run. In default mode,
write the final decoded prefixes to separate binary files and stream any
remainder from each decoded length. Retain partial files and report incomplete retrieval.
Cancellation closes local connections and leaves the remote process alone.
The [command interface](../../examples/controller/README.md) separates
controller failures from remote outcomes and retains full Windows exit codes.

### Live following and timing

Use `--live` to start without waiting and follow stdout and stderr in
parallel with the process wait. Determine live completeness from the
follow frames. Live collection uses neither prefixes nor file sizes
from the process observation. Each `--log` adds a remote path pattern
and implies live mode. Use a worker per synchronous client stream
so a quiet stream cannot block its siblings or the process wait.
Pass the stream timeout to `follow_stdout`, `follow_stderr`,
`logs.follow` and `logs.collect`. Use the client's typed events and
retry only `TransientTransportError` for stream failures.

When logs are requested, reserve the results directory and open the log
stream before submitting the command. Require HTTP 200 and the follow
media type. Retry transient connection failures under the live recovery
policy. A rejected request prevents submission. Start reading in a worker
as soon as the headers confirm acceptance, then submit without waiting
for a cursor or for existing logs to finish downloading. This reduces
the chance of missing early rotations. The headers do not guarantee that
the first poll has run. Start following stdout and stderr once the agent
returns a process ID.

All intervals are in seconds. Slower simulated targets can need more
time to connect, deliver data or finish collecting logs independently.

| Option | Default | Meaning |
|---|---:|---|
| `--heartbeat-seconds` | 5 | Requested quiet interval for live streams (1 to 300, ADR 0046) |
| `--stream-timeout` | 15 | Inactivity before reconnecting a live stream |
| `--connect-timeout` | 15 | Connection establishment timeout |
| `--read-timeout` | 90 | Inactivity timeout for ordinary requests |
| `--log-drain-timeout` | 30 | Overall deadline for final log collection |
| `--submission-recovery-timeout` | 300 | Positive finite limit on starting retries of a command submission. |
| `--recovery-timeout` | 0 | Limit on each continuous read outage. Zero allows unlimited retries. |

Require the stream timeout to exceed the heartbeat interval and the
ordinary read timeout to exceed the 60-second process wait. Both need
room for scheduling and network delays.

### Live recovery

Retry transient network failures during live following with increasing
delays. A long outage need not end monitoring of a command that can run
for days. Measure recovery time from the first failure and reset it on
successful recovery. Report loss and recovery on standard error. Keep
Ctrl+C effective during retries. A recovery attempt cannot extend the
final log collection deadline.

For live reads and process lookups, retry connection refusal, reset or
abort, connect and read timeouts, temporary DNS failures, unreachable
networks or hosts, and premature transport disconnects. Resume output
at the end of the last complete frame kept and logs at the last committed
cursor. A normally terminated HTTP response ending inside a frame is
malformed. Fail on TLS verification errors, malformed HTTP or application
responses, any HTTP error status (including unknown processes, invalid
cursors and rejected offsets), and local filesystem failures.
Submission uses its own budget as described above.

Track each live stream and the process wait independently. Retry once
immediately. For subsequent retries choose a random delay between half
and all of a ceiling that starts at one second, doubles on each failure
and stops at 30 seconds. This spreads attempts when many controllers
lose connectivity together.

Reset the backoff and outage timer on a complete output data frame or
heartbeat, a committed log batch (including a repeated cursor), or a
valid process lookup for the affected operation. A connection that
opens and drops before delivering progress still counts as an outage.
After a failed process wait, request the process without waiting and
verify its identity and state before resuming long waits. Otherwise a
healthy 60-second wait could exhaust a shorter recovery budget. Allow
time for a heartbeat when setting a finite stream recovery budget.

Use a monotonic clock for recovery and final collection deadlines.
An outstanding network call can outlive a deadline. Ignore late read
results before writing evidence. In both modes the submission deadline
only limits starting another attempt. A valid outstanding submission
reply still establishes identity.

### Application log segments (Q77)

Collect matching logs from the beginning, including existing content.
Apply a group only after its cursor arrives (ADR 0033). Each `found`,
including one after resume, starts a new segment. A `truncated` event
starts another at zero. A `renamed` event keeps the segment.

Record lifecycle events in `logs/events.jsonl` with the response sequence
and response-local file number where available. Create a numbered binary
file under `logs/` only on the first committed data for a segment. Journal
its local filename, response sequence, file number, current remote path
and starting byte offset. Reconnecting to quiet logs then leaves a record
of discovery without creating empty files.

The coordinator alone writes evidence. Advance the cursor only after
all writes and file closes for that batch succeed. On a storage error
retain partial evidence and end the affected collection. Replaying a
partially written batch could duplicate bytes.

### Final log collection (Q78)

When the controller learns the process has finished, start a configurable
deadline of 30 seconds by default. Stop continuous log following, discard
any uncommitted group and request `once=true` from the last committed
cursor. Without a cursor, start from the beginning. Keep committing
complete groups until the response ends or the deadline expires.

At handoff, invalidate the live attempt and cancel its stream. Each
worker uses the resume position captured at launch. Ignore all messages
from superseded attempts, including accepted headers, errors and
completion. A worker blocked opening a request cannot commit evidence,
so final collection can start without joining it. Preserve the existing
outage deadline until progress. An uncommitted observation of a transient
file or warning may be unavailable on replay (ADR 0033).

Other writers can keep the request busy indefinitely, so incoming data
and retries do not extend the deadline. On expiry retain committed evidence
and report incomplete log collection. This deadline applies only to
application logs. It does not limit command execution or the retrieval
of captured stdout and stderr.

### Collection failures

After submission, a permanent failure of stdout, stderr or application
log following ends only that collection. Report it immediately on standard
error, retain partial evidence and continue the other streams and process
wait. Return status 2 even if the command succeeds. Preserve the remote
outcome when known.

If process monitoring fails permanently, the controller can no longer
determine when to finish log collection. End all local operations in that
case or if the results storage becomes unusable, and return status 2.
Ctrl+C ends all local operations with status 130. None of these failures
or cancellations stops the remote command.

### Reporting collection completeness

Live mode writes captured bytes as they arrive to `stdout` and `stderr`
in the results directory. Require the framed output media type and
complete frames (ADR 0046). Include `stdout_complete` and `stderr_complete`
in both modes whenever the remote outcome is known. Each flag reports whether all
available captured bytes for that stream were retrieved. It cannot prove
that the command wrote every intended byte. Any false flag makes the
controller exit with status 2 unless cancelled. Ctrl+C takes precedence
with status 130. If the outcome is known, report it with unconfirmed
streams marked incomplete.

When logs were requested, include `logs_complete` in the finished
command's JSON summary. A committed `truncated`, `lost` or `error` event
signals possible loss. Journal the event and keep collecting available
evidence. Any such event, permanent log stream failure or expiry of the
final collection deadline sets `logs_complete` to false and makes the
controller exit with status 2.
Preserve the remote outcome and exit code even when collection fails.

Normal rotation, rename and successful reconnection alone do not flag
loss. A true value means collection finished without a detected gap.
Files that appear and disappear between polls can go unseen (ADR 0033).

### Standalone file transfers (FILE-1, FILE-2)

Use one installed `Client` and its public file operations. Override the
read timeout on the checksum request alone (ADR 0054). Keep local
recovery policy in the example so framework consumers can choose their
own evidence and retry rules.

Run one `--upload LOCAL REMOTE` or `--download REMOTE LOCAL` per invocation,
independently of commands, results directories and live options. Use the
same mutual TLS connection settings. Send the absolute remote path as a
query value in the target's syntax (ADR 0032). Stream regular files with
bounded buffers. A transfer has no overall time limit.

Retry only `TransientTransportError` with the same diagnostics, backoff
and continuous outage budget as commands. The connect timeout (15
seconds) also bounds individual socket writes in the locked urllib3.
The read inactivity timeout (90 seconds) has no process wait minimum here.
Zero recovery timeout means unlimited recovery. Only additional download
bytes written or a successful upload reset recovery, never reconnection or
a successful metadata probe. Check the monotonic deadline during retried
uploads and before accepting retry results. A blocked call can outlast
the deadline. Local errors, TLS rejection, HTTP errors,
invalid responses and integrity failures are permanent. Keep Ctrl+C effective.

**Upload.** PUT the full file with its length. Hash the bytes sent and
check the returned size and SHA-256 on both creation and replacement.
The agent hashes during the write. After a transient failure repeat from
zero only if the local source still matches its initial metadata. A lost
response may follow a committed replacement. The caller must control the
destination while retrying. Do not probe it with a second full read.

**Download.** Fetch the regular file's metadata before starting, before
each resumed read and at completion. Compare size and the full modification
timestamp. Save a sibling `LOCAL.part.json` with `version` 1, `agent` (HTTPS
origin), `path`, `size`, `modified_at` and `verification` (`metadata` by
default or `sha256`). Use the length of `LOCAL.part` as the offset. Reject
an oversized partial. Require HTTP 200, raw octets and Content-Length
equal to the remaining bytes. Check the final local length too.

Refuse an existing destination. Create both working files exclusively
unless `--resume` explicitly continues a matching pair. Require matching
origin and remote path. Keep SHA-256 verification if previously requested,
persisting any upgrade before appending. Require regular working files
without symbolic links. A mistyped origin or path leaves the pair untouched.
Do not bind resume to a boot or process lifetime because evidence can survive either. The caller
must ensure the endpoint still belongs to the intended target and use one
writer per local destination. Matching metadata cannot detect every rewrite.

With `--verify-sha256`, hash retained bytes on explicit resume and new
bytes as they arrive. Compare against one remote checksum request after
retrieval, with its own read timeout (`--checksum-timeout`, default 300
seconds). A silent request can outlast a network intermediary. Retrying
automatically could make the target repeatedly read the entire file.
If verification is unavailable, retain the pair for explicit resume
without downloading the bytes again. Distinguish a confirmed mismatch
from unavailability. On metadata or digest mismatch preserve evidence
and mark the sidecar with `mismatch: true` to refuse further resume even
if the source changes back. Use another destination or deliberately
remove the evidence before starting again. Publish only after all checks succeed, without
overwriting an existing file, even if it appeared during transfer. Then
remove the working files. Publishing by hard link requires a local
filesystem that supports links and avoids a second copy of a large dump.

**Reporting.** On success exit 0 and print one JSON object with `operation`
(`upload` or `download`), remote `path`, `size`, `verification`, `sha256`
when verified by digest and, for downloads, `resumed_from` (initial local
prefix length, zero for a fresh transfer). Otherwise report failures and
retained evidence on stderr, without a success summary. Exit 2 on failure
or 130 on cancellation.

## Alternatives considered
- **Request output on every wait (Q86).** It saves a lookup at completion,
  but every unfinished wait can read and encode the same 64 KiB per
  stream. At one wait per minute with both prefixes full, 1,440 replies
  carry about 240 MiB of base64 per day that the controller discards.
  The existing output option lets the controller avoid that work without
  adding a server option or changing the one-request short command path.
- Attaching transfers to command execution would couple evidence retrieval
  to the command that produced it. A standalone download works after a reboot.
- Always hashing downloads on the target adds a second full read. Hashing
  first also delays collection while volatile evidence might disappear.
- Automatically adopting or discarding a partial can mix or lose evidence
  from another run. Explicit resume keeps that choice with the caller.
- Stopping log collection immediately on process completion can miss
  diagnostics written between the last poll and the command's exit.
- Appending by remote path and offset could join unrelated logs if two
  equally long files exchange names during a disconnect. File numbers are
  local to a response. Separate segments preserve the bytes without
  requiring a new cross-response identifier in the API.
- The standard HTTP client would require managing connections and distinct
  timeouts by hand. The standard SSL loader can accept garbage alongside
  valid certificates and does not expose each certificate's CA flag.
- Starting with a generated client or SDK would settle an interface before
  learning which operations need shared handling. A second acceptance
  harness would duplicate native process and certificate setup.

## Consequences
Run the exercise in hosted CI alongside the Go suite (ADR 0022). Record
API gaps as open questions in the design before building on the affected
operation. The supported Python client provides protocol operations
for the example (Q35, ADR 0021). Keep the workflow tests and application
policy in the example.
