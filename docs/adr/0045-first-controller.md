# 0045. Exercise the HTTP contract with a standalone Python controller

- **Status:** accepted
- **Date:** 2026-12-13

## Context

The Go client and agent can agree on a response that a second
implementation cannot use. The M6 controller exercises the HTTP
contract (ADR 0012) from Python. Its [framework trials](../review-2026-12-framework-api.md)
informed the boundary between the supported client and application
policy (Q35).

## Decision

Run the [standalone controller](../../examples/controller/README.md)
against an HTTPS agent. The test harness owns agent startup and test
provisioning. Use a locked, non-package uv project and one installed
[Python client](0054-python-client.md) per invocation. The client owns
protocol validation. The example owns retries, cancellation, evidence
and reporting so other consumers can choose their own policies.

Use synchronous urllib3 for streaming, connection reuse and separate
connect and read timeouts. Disable redirects and automatic retries.
Use cryptography to check every PEM block for CA basic constraints and
reject non-whitespace outside the blocks. Trust only those validated
certificates in a fresh TLS context. Verify the chain and validity,
disable hostname matching in TLS and urllib3 (ADR 0008) and reject encrypted
client keys without prompting.

For OPS-8, [inspection](../../examples/controller/README.md#inspect-the-agent)
uses the private `Client._inspect_document()` helper. Validate known fields
and preserve unknown fields from one response because a second request
could reach a replacement agent. Public `inspect()` can identify a release
without an instance ID. The CLI requires a nonempty string `instance_id`
to bind subsequent work ([ADR 0053](0053-serving-instance-identity.md)).
Leave target assignment, environment and readiness checks to the
orchestrator so inspection remains useful when admission is blocked.

For PROC-1, PROC-2, PROC-3, PROC-9 and PROC-12, both
[command modes](../../examples/controller/README.md#run-a-command)
use public process operations. Build one immutable `StartRequest` with
an argument list, separate capture, a fresh request ID and the instance
ID supplied by the orchestrator. Never refresh that identity on retry.

### Command recovery across agent restarts (REL-4)

Recover on the same target with retained state. A network break and an
agent restart require the same requests. Probing `/v1/agent` adds work
and neither start time nor boot ID proves machine identity (Q79).
Authenticate each new connection (ADR 0041). Treat interruption as final
and preserve its reason, including `reboot` or `runner_lost` (REL-2,
ADR 0029). Never launch a replacement command.

Replay a transiently failed submission with the same body and request ID.
Omit the wait so identity can return immediately. Keep default mode's
inline output request. Accept 201 or 200 and validate request ID, process
ID and state before reporting recovery. Once identified, recover only by
GET. An unknown process ends monitoring.

**Unresolved submissions (Q99.3).** Only a known admission refusal on the
first attempt, identified by HTTP status and structured error code, proves
that submission launched nothing. A refusal after a lost reply cannot
rule out earlier execution. A 404 after removal during a wait, an invalid
success response, a server failure after possible acceptance or cancellation
with submission outstanding also leaves execution uncertain.

Report the original request and expected instance IDs, any verified process
ID and the cause. Require reconciliation before authorizing new work.
Leave history searches to the orchestrator. A missing record cannot rule
out execution (ADR 0053).

Start a finite monotonic submission budget at the first transient failure.
Start no retry at or after expiry. Accept a valid outstanding reply even
after expiry because it resolves uncertainty. One immediate replay can
miss a restart and unlimited retries risk running stale work. Even bounded
retries can duplicate work if the record disappears while the same
instance serves (ADRs 0027 and 0030).

### Default output after a wait (Q86)

Request a wait and both inline prefixes on initial submission (ADR 0043).
Once the ID is known, wait without output. When a wait or recovery probe
reports completion, retain the outcome with both streams incomplete
before requesting both prefixes in one GET. This saves a request for
small outputs. Save both prefixes before reading continuations sequentially
to limit connections and preserve early diagnostics if one stream stalls.

Either file can fail the combined read. Only an HTTP 500 with code
`internal` within the recovery budget permits a fallback. Raw bytes carry
no identity, so first repeat the lookup without output or waiting.
Retry transient failures of this check under the same outage deadline
without repeating the prefix request.

For either lookup require matching process and request IDs, finished
state, outcome and exit code. Failure or expiry leaves both streams
incomplete and preserves the original outcome. A verified lookup can
refresh cleanup status. After successful fallback verification, read
each valid stream from zero even if metadata reports zero, since a
failed size check can look like an empty file.

Resume each raw read at the number of bytes saved, including its prefix.
Reject malformed framing before saving bytes from that response. Require
coverage of the greatest end seen at completion, verification or during
reads, since a surviving child can append before a disconnect. A valid
snapshot ending short can add evidence. Mark it incomplete and stop that
stream even if it also disconnects. Treat invalid observations as
incomplete. Unlimited recovery on the first stream can delay the second.

### Results and cancellation

Reserve a fresh results directory before submission to protect earlier
evidence. Keep the remote result separate from local status to preserve
full Windows exit codes. Cancellation ends local work, including retries
during backoff, and leaves the remote command alone.

### Live following and timing

In [live mode](../../examples/controller/README.md#live-output-and-logs),
submit without waiting. Once identified, follow both outputs alongside
the process wait. Give each synchronous stream its own worker so a quiet
stream cannot block the others. Use framed output (ADR 0046) independently
of process prefixes and size observations.

When collecting logs, require HTTP 200 and the follow media type before
submission. Begin reading existing content immediately. Submit as soon
as headers confirm acceptance to reduce exposure to early rotations
without waiting for a cursor or a backlog. Acceptance can precede the
first poll.

### Live recovery

Apply the [recovery schedule](../../examples/controller/README.md#timeouts-and-recovery)
independently to each stream and process wait in both modes. Retry only
`TransientTransportError`. A premature disconnect can qualify. A normally
terminated response ending inside a frame is malformed. TLS rejection,
HTTP errors, invalid responses and local failures, even local timeouts,
do not authorize retries.

Retry immediately once, then randomize each delay between half and all
of a ceiling that doubles from one second to 30 seconds. This spreads
reconnections across controllers. Use the same schedule for submission
with its separate budget.

Measure each outage from the first failure on a monotonic clock. Discard
late reads before writing evidence. Reset backoff and the outage timer
only on progress. Count a complete live data frame or heartbeat, a
committed log batch even with a repeated cursor, or additional raw
bytes written. Resume after the last retained frame or committed
cursor. After a failed wait, verify process identity
and state without waiting so a healthy long wait cannot exhaust a short
outage budget. Command execution has no overall deadline.

### Application log segments (Q77)

Apply a group only after its cursor arrives (ADR 0033). Only the
coordinator writes evidence. Advance the cursor only after all batch
writes and closes succeed. On storage failure retain partial evidence
and end that collection because replay could duplicate bytes.

File numbers are response-local. Journal lifecycle events and start a
new segment on discovery, including after resume, or at zero on truncation.
Keep the segment across a rename. Allocate a file only on the first
committed data so reconnecting to quiet logs creates no empty segments.

### Final log collection (Q78)

On learning of completion, start a fixed monotonic deadline for logs
alone. Cancel and supersede the live attempt, discard uncommitted groups
and request `once=true` from the last committed cursor or the beginning.
A transient file or warning may disappear before replay (ADR 0033).

Capture each worker's resume position and mode at launch. Ignore every
message from superseded workers, including acceptance, errors and
completion. A worker blocked opening a request cannot commit evidence,
so start final collection without joining it. Preserve any existing outage
deadline until progress. Other writers can keep logs busy indefinitely,
so neither progress nor retries extend the final deadline.

### Collection failures

After submission, a permanent stream failure ends only that collection.
Report it promptly and preserve partial evidence. Continue the other
streams and process wait while storage remains usable. Stop local work if
storage becomes unusable. A permanent monitoring failure also ends local
work because the controller can no longer determine when to finish log
collection. Leave the remote command alone.

### Reporting collection completeness

Report known outcomes even on collection failure or cancellation.
Completeness describes retrieval of available capture. It cannot prove
the command wrote every intended byte. Unconfirmed streams remain
incomplete. Incomplete retrieval makes the controller fail even on
remote success. Cancellation takes precedence.

A committed `truncated`, `lost` or `error` event indicates possible loss.
Keep collecting and mark logs incomplete, as on permanent failure or
drain expiry. Rotation, rename and successful reconnection alone do not
indicate loss. Files can appear and disappear between polls (ADR 0033).

### Standalone file transfers (FILE-1, FILE-2)

Use public file operations for
[standalone transfers](../../examples/controller/README.md#standalone-file-transfers)
of regular files with bounded buffers (ADR 0032). Apply the same retry
schedule without an overall deadline. Only additional download bytes
written or a successful upload reset recovery. Check expiry during upload
retries and before accepting retry results. See
[transfer timeouts and reporting](../../examples/controller/README.md#transfer-timeouts-and-reporting).

**Upload.** Check the returned size and SHA-256 against the bytes sent
on creation or replacement. A lost reply can follow a committed write.
Require control of the destination and unchanged local source identity,
size and modification time before repeating the whole upload. Avoid a
second full read to probe the destination.

**Download.** Create working files exclusively. Explicit resume requires
two regular files without symlinks, matching origin and exact remote path,
and a partial length within the source size. Evidence can survive a reboot
or agent replacement, so the caller must verify target assignment.
Require one writer. Compare size and full modification timestamp before
starting, before resumed reads and at completion. Check response framing,
remaining length and final local size. Matching metadata can hide rewrites.

Persist any upgrade to SHA-256 before appending and never downgrade on
resume. For SHA-256, hash retained bytes and new data. Override the read
timeout only for the single remote checksum request after retrieval
(ADR 0054). A silent request may outlast an intermediary. Retries could
repeat a full target read. Preserve the pair for explicit resume if the
checksum is unavailable. Mark confirmed metadata or digest mismatches
to prevent resume even if the source changes back.

Publish only after verification. A hard link avoids copying a large dump
and protects a destination created during transfer. Remove working names
after publication.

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
