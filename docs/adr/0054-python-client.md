# 0054. Python client for the test framework

- **Status:** accepted
- **Date:** 2026-12-24

## Context

A controller runs synchronous tasks, sometimes in parallel on one assigned
device. A worker can disappear while its remote command continues. The
controller also needs to inspect and update a device before a job, even
when the installed agent differs from the pinned release.

[ADR 0021](0021-repository-layout-and-client.md) sets the boundary between
protocol and application. Q87 defines the interface, compatibility and
delivery of that client (CONN-4, SEC-5, OPS-8, PROC-2, PROC-4, REL-4,
FILE-1 to FILE-5 and LOG-1 to LOG-4).

## Decision

### Calls and resource lifetime

Build a handwritten, typed, synchronous `remote-agent-client` package in
`python/` with the import name `remote_agent`. Use the mutual TLS and
connection handling exercised by the [example](0045-first-controller.md)
with urllib3 and cryptography. Disable automatic retries and redirects.
Callers control reuse, connect and read timeouts, and recovery budgets.

Use a context-managed `Client` with `inspect()`, `processes`, `files` and
`logs`. Group release operations under `releases` when M8 defines them.
Return immutable snapshots. Take explicit process IDs so another client
can resume observation. Keep process deadlines separate from the wait
on a response and from transport timeouts. An expired wait can return a
running process.

Create a client inside each worker process. Never pass live connections
or pools across a process boundary. Threads may share a client. Open
streams and waits must leave independent requests such as stop and
inspection able to proceed. Give each stream one reader, explicit close
and context management. Close streams and the client deterministically.
Discard an interrupted connection before reuse. There is no guarantee
that closing a client interrupts every blocked call in another thread.

### File inspection (Q87.4a)

Use `Client.files.stat(path)`, `space(path)` and `checksum(path)` for
independent observations (FILE-1, OPS-8). Return frozen `FileInfo`,
`FilesystemSpace` and `FileChecksum` snapshots respectively. Pass target
paths as strings. Local path rules can change a Windows path on a Unix
controller or the reverse. Send the caller's spelling and keep the
agent's cleaned path in each result that carries one. Preserve the
original UTC modification timestamp string because a conversion to
Python datetime can discard sub-microsecond precision.

`checksum(path, *, read_timeout=None)` uses the client read timeout by
default. A positive finite override within the platform timeout limit
applies to this request alone. Keep the connect timeout and shared pool
unchanged. A large file can take longer to hash than the normal interval
between reads. A second client would require another TLS connection.

For stat, checksum and upload, require a single unencoded
`application/json` success reply of at most 1 MiB. These small records
authorize publication of evidence or confirmation of an upload. Reject
unexpected representations before trusting even a matching digest.

Each call makes one request. A checksum reads the entire remote file
and returns its own byte count. A separate stat could describe another
revision. Capacity is an observation for the agent account and reserves
no space.

### Directory management (Q87.4b)

Expose three single-request operations on `Client.files` (FILE-1,
FILE-3, FILE-5). Options are keyword-only booleans, false by default.
Keep the target responsible for path handling and traversal (ADR 0032).

- `mkdir(path, *, exclusive=False)` returns an immutable `DirectoryResult`
  with directory `info` and a `created` flag from the response status.
  It creates missing parents. Require 201 for exclusive creation. A
  preliminary check would race another creator, and a conflict after
  a lost reply cannot prove who created the directory.
- `list(path, *, recursive=False)` returns a frozen `FileListing` with
  an ordered tuple of `FileInfo` entries. A nested directory read failure
  sets that entry's `error` and makes `complete` false. Other entries
  remain usable for evidence collection. Validate the entire JSON
  document before exposing entries so a truncated response cannot be
  mistaken for a finished traversal. Apply the client's 16 MiB decoded
  JSON limit. Walk smaller directories separately for larger trees.
- `remove(path, *, recursive=False, missing_ok=False)` returns `None`.
  Only explicit `missing_ok` suppresses HTTP 404 with `file_not_found`.
  A failed removal can leave a partial tree. Do not retry automatically
  because new files could appear at the same path.

### Example integration (Q87.2b)

`Client.inspect()` is the sole public inspection method. The
[example CLI](0045-first-controller.md) must preserve fields unknown to
the wheel and distinguish an absent observation from a JSON null.
Reconstructing the document from a snapshot loses that distinction.
A second request could reach a replacement agent. A private helper
therefore returns both the validated snapshot and the original object
from one response. Keep the object out of the immutable snapshot.

The example and wheel come from the same revision. Use public calls
for transfers, submission, observation, output and live collection.
Confine private access to the inspection helper. The example checks the
original request ID on lookup and owns retry decisions, source stability,
partial files and publication
([ADR 0045](0045-first-controller.md)). Neither the pool nor the wire
document is part of the supported framework interface.

### Submission and observation

Build a frozen, keyword-only `StartRequest` before calling
`client.processes.start(request)`. Require an explicit request ID and
the instance ID from a verified inspection. Accept exactly one of
`argv` and `script`. Copy a list or tuple of arguments into a tuple,
reject strings and bytes as argument sequences, and copy and freeze
mappings and nested options. Mutating the caller's inputs must never
change a replay. Provide a helper for generating request IDs.

Each call makes one attempt. Keep wait and inline output preferences
on the call so recovery can change them without changing the request
fingerprint. After a lost reply the caller may explicitly repeat the
original request under the [retention rules](0027-start-requests.md).
Never refresh its instance ID. A later refusal or an unsuccessful search
cannot disprove earlier execution. Once the process ID is known, use it
for lookup. Defer a public request serialization format.

Distinguish transport, TLS, protocol and agent API errors. Preserve the
HTTP status, agent code and diagnostic for an API error. Return outcomes
including nonzero exit, timeout, interruption and launch failure as
process data. A later output error leaves a known outcome intact.

Stream binary data with byte offsets. Validate framing across arbitrary
HTTP chunks. Expose complete log groups with opaque cursors. An
incomplete group cannot advance the cursor. The consumer saves progress
after saving the corresponding data. It owns retries, verification,
application readiness and evidence layout.

### Communication failures (Q87.3c.1)

Expose `TransientTransportError` under `TransportError` for interruptions
that may clear without a configuration change (PROC-2, REL-4). Include
timeouts, temporary DNS failure, refused or lost connections, unreachable
networks or hosts, premature disconnects and unexpected TLS EOF. Keep
certificate failures, TLS alerts, permanent DNS failures, malformed
replies and unclassified failures outside this category.

A broken error body must not turn an HTTP refusal into a transient
failure. Once an unexpected status is known, report a structured
`AgentError` if available, otherwise a `ProtocolError` identifying the
status. An unreadable reply cannot establish whether execution began.

The client makes one attempt. The controller knows the operation,
retention constraints and deadline. It decides whether to try again.
Classifying failures in the client keeps callers independent of urllib3
and avoids replaying a command on every transport error.

### Process calls (Q87.3a)

Use `new_request_id()` once per intended command. Pass a `StartRequest`
with that ID and `expected_instance_id` to `client.processes.start`.
Both `start(request)` and `get(process_id)` accept keyword options
`wait_seconds=None` and `include_output=False`. Omit the wait by
default. Zero asks for an immediate wait. Accept 0 through 3600 whole
seconds. `wait(process_id, timeout_seconds=20)` uses the same lookup
with one bounded wait, leaving room under the default 30-second socket
read timeout. Its keyword options also include `include_output`.
Never extend a caller's transport timeout.

Return a frozen `Process` for new and repeated starts and lookups.
Check the echoed request ID on start and process ID on lookup.
Preserve additive outcome and interruption strings. Keep inline bytes
and the `more` flag together on each separately captured stream
([ADR 0043](0043-wait-and-output-on-start.md)). Absence of inline data
differs from an empty prefix. Completion and containment cleanup are
separate observations.

### Independent capture observations (Q87.3c.2)

An invalid output prefix must not hide command acceptance, a verified
outcome or the other stream's evidence (PROC-2, PROC-3, PROC-12).
Decode each stream independently on start, get, wait, list and stop.
Use the same three states on every `Process` snapshot.

- `None` means the stream has no separate capture.
- `CapturedOutput` holds a valid size and, when requested, a valid prefix.
- `InvalidOutput` is a frozen value with a diagnostic `reason: str` and
  `size: int | None`. Keep any independently valid nonnegative int64
  size so a subsequent shorter read cannot hide missing bytes. Expose
  no prefix or continuation flag from an invalid stream.

Missing file observations, invalid sizes, unexpected prefixes and
inconsistent prefix data or flags affect only their stream. A distinct
type lets callers narrow to a valid capture without guessing from
nullable fields. Leave collection policy to the caller. No additional
request can recreate the original observation reliably.

Reject invalid process identity, lifecycle and capture configuration
with `ProtocolError` as usual, including an output object for a discarded
or merged stream. Separate raw reads retain their framing rules.

### Process management (Q87.3b.1)

`client.processes.list(*, state=None, labels=None, limit=100, after=None)`
returns one frozen `ProcessPage` containing a tuple of `processes` and an
optional `next` position. Each call bounds work and lets the caller
decide whether to continue. Apply every label in the mapping. Keep
filters unchanged and pass `next` as `after` even on an empty page.
The scan can advance past filtered records. Reject a continuation that
does not advance ([ADR 0039](0039-process-list-in-pages.md)).

`stop(process_id)` requests a stop once and returns the current
`Process`. The command may finish before the reply or remain active
afterwards. Its original grace period stands. Leave waiting and any
external escalation to the caller. `remove(process_id)` returns `None`
only on successful deletion. Preserve refusals and missing records as
`AgentError`. Removing a record also deletes its output and releases
the request ID, so collect evidence and finish recovery first
([ADR 0030](0030-removing-processes.md)).

### Finite captured output (Q87.3b.2)

`client.processes.stdout(process_id, *, offset=0)` and `stderr` open
one finite GET ([ADR 0028](0028-output-by-offset.md)). Both return
a `ReadStream`, a single-reader context-managed iterator of bounded
binary chunks. This keeps memory independent of capture size and leaves
decoding and storage to the caller. Expose the read-only `end_offset`
before iteration, equal to the requested offset plus the response
length. At the end of the capture the iterator is empty.

Require HTTP 200, unencoded octets, no transfer encoding and one
unambiguous decimal Content-Length. Require one application/octet-stream
Content-Type without commas, even in parameters, so a combined header
cannot hide a second media type. Reject malformed framing before
delivering bytes. Salvaging bytes with an unreliable boundary could
make the consumer resume at the wrong position. With valid headers,
deliver partial reads as they arrive and report a premature disconnect
as a transport failure. Release the connection on exhaustion. Discard
unread responses on early close or failure. Closing is repeatable and
never stops the command.

Resume explicitly from the bytes retained, including any inline prefix.
Remember the greatest observed end separately, even across failed reads.
A surviving child can append after command completion. A shorter retry
cannot establish that all previously observed bytes were collected.

### Live captured output (Q87.5.1)

Use `client.processes.follow_stdout(process_id, *, offset=0,
heartbeat_seconds=5, read_timeout=None)` and `follow_stderr` with the
same arguments (PROC-4, LOG-1, LOG-3, ADR 0046). Open one request and
validate the response headers before returning, even when the process
is silent. Always request framed output. Validate the offset as for
finite reads and the heartbeat as a whole number from 1 through 300.
The inactivity timeout defaults to the client setting and must exceed
the heartbeat interval. Allow a per-request override. Neither interval
limits command duration.

Return an `OutputStream`, a single-reader context-managed iterator of
immutable `OutputData(offset, data)` and `OutputHeartbeat()` events.
Heartbeats show stream health without advancing the offset. Preserve
binary payloads and validate contiguous offsets. Skip unknown events
including their bounded payloads. A clean HTTP end inside a frame is
a protocol error. Require urllib3 to report HTTP completion even at a
frame boundary. An agent abort omits the final zero chunk. As for
archives, urllib3 can accept EOF after recognizing a zero size but
before the closing line or trailers are complete. The agent sends no
trailers. Discard partial frames. The caller reopens from
bytes retained and owns any retries. Only read bounded, unambiguous
JSON on an error status because a proxy can send an endless stream.

Use `cancel()` from another thread to interrupt observation after open.
Keep the connection out of reuse so shutdown cannot affect a later
request. On Windows, socket shutdown can leave a TLS read waiting for
the peer until the next heartbeat or timeout. During live iteration,
check cancellation locally at short intervals below the buffered reader.
Preserve the original inactivity deadline across those checks. Other
platforms wake the reader by shutting down the response socket.
Reader-side `close()` and context exit release resources.
Neither operation stops the command. Cancellation cannot interrupt
application code or opening the request.

Delivery, completion and cancellation race. Keep events already
handed off. If cancellation wins, discard pending frames and raise
`StreamCancelledError` once on the pending or next read, then exhaust.
This direct subclass of `RemoteAgentError` distinguishes a deliberate
stop from normal completion and retryable failure. Repeated cancellation
and cancellation after completion are harmless. An explicit reader close
can abandon observation without another read.

### Collect application logs (Q87.5.2.1)

Use separate operations because recording current ends before starting
work must never consume history (LOG-2 to LOG-4, ADR 0033). Pass a sequence
of 1 to 64 target paths or patterns. The agent interprets target syntax.
Use the client inactivity timeout unless overridden.

- `client.logs.baseline(paths, *, read_timeout=None)` requests
  `once=true&start=end`. Return immutable `LogBaseline(cursor, files)`
  with a tuple of `LogFound` observations only after normal completion.
  Files are observed individually. No matches is valid, even when a
  wildcard directory cannot be listed. Check for required files before
  starting work. If any errors were reported, raise a picklable
  `IncompleteBaselineError` with all of them in its `errors` tuple.
  Returning a partial cursor risks counting history as new evidence.
- `client.logs.collect(paths, *, cursor=None, read_timeout=None)` requests
  `once=true`. Return a context-managed `LogStream` with the same eager
  open, reader ownership and cancellation as captured output. A busy
  writer can keep it open indefinitely. The caller owns the overall
  deadline. Only normal exhaustion after a cursor and clean HTTP end
  establishes completion.

Yield immutable `LogBatch(events, cursor)` at each cursor, even with an
empty tuple because a failed drain can change the cursor silently.
Keep completed batches on interruption and discard unfinished groups.
Save the opaque string with the effects of its batch. Resume explicitly
on the same target with the same paths. Reject an empty cursor locally
because it starts over. Never retry or reset a refused cursor.

The `LogEvent` union includes `LogFound(file, path, offset)`,
`LogData(file, offset, data, path)`, `LogRenamed(file, path)`,
`LogRotated(file, offset)`, `LogRemoved(file, offset)`,
`LogTruncated(file)`, `LogLost(path, offset)` and
`LogError(message, path=None, file=None)`. These immutable observations
let the caller decide how to handle missing evidence. Use the response's
file number to validate contiguous offsets and lifecycle changes.
Data carries the last announced path, which two files can share during
rotation. A numbered error can precede another read or silent retirement.

Enforce the wire limits on payloads and group data. Skip unknown frames
with their payloads, counting them toward group limits. Bound header
bytes, event count and retained file state separately so repeated errors
cannot grow memory indefinitely. Apply the group limits across the whole
baseline response because it returns one result. Report malformed streams and exceeded
decoder limits as `ProtocolError`.

### Follow application logs continuously (Q87.5.2.2)

Use `client.logs.follow(paths, *, cursor=None, heartbeat_seconds=5,
read_timeout=None)` for LOG-2 to LOG-4 (ADRs 0033 and 0046). Return
the same single-reader `LogStream` as `collect` with the same batch
validation, limits, cancellation and explicit recovery. A distinct
method makes completion unambiguous. Keep scheduling and backpressure
in the controller because only it knows when evidence is safely stored.

Request an explicit heartbeat with the same validation as live captured
output. Omit `once` and `start`. Opening confirms request acceptance.
The first filesystem pass can still be pending. Return every cursor
as a batch. An empty one can signal a quiet interval or a position
change. Preserve file positions across batches within a response.

A continuous response has no normal end. Even clean HTTP completion
immediately after a cursor raises `ProtocolError`. A broken connection
or timeout raises a `TransientTransportError` subclass. Neither failure
invalidates a batch already delivered. The caller decides whether to
resume from its last saved cursor. A new response has new file numbers.

Command completion does not end observation. Cancel the live stream.
If the reader writes evidence, let it finish the current commit and
join it before calling `collect` from the committed cursor. A sole
coordinator that discards late messages can switch without joining
the reader (ADR 0045). Apply a separate overall deadline to final
collection. Save raw bytes or checkpoint partial records with the cursor
because batches can split even a UTF-8 character. Record interpretation
belongs to the caller.

### Finite file reads (Q87.4c)

`client.files.read(path, *, offset=0)` opens one finite GET using the
target path and a nonnegative signed 64-bit byte offset (FILE-1, FILE-2,
ADR 0032). It returns the same `ReadStream` as captured output. Apply
the same framing and lifetime rules, with chunks of at most 64 KiB.
Use the offset query alone. A partial-content status or Content-Range
would introduce a second interpretation of the byte positions.

The absolute `end_offset` is available before reading and after a
disconnect. At EOF an empty response succeeds. An offset beyond EOF
raises the agent's 416 error. The length at open bounds the transfer
but does not identify the file or freeze its contents. A replacement
or rewrite can change bytes without changing that length.

Resume explicitly from the bytes retained by the destination. A
consumer may have saved only part of the last chunk. The caller owns
source stability, verification, persistence and retry policy. A separate
stat or checksum cannot make a read atomic and would add work to every
transfer. Leave following and archive delivery to their own protocols.

### Verified uploads (Q87.4d)

Use `client.files.write(path, source, *, create_parents=False, mode=None)`
for bytes. A binary reader requires the additional keyword `size`
(FILE-1, FILE-2, ADR 0032). This lets a controller write small inputs
directly and stream a larger artifact without passing local paths to
the client. Read exactly that many bytes from the current position,
without seeking or closing the reader. The caller owns source stability
and can check a recovery deadline in its reader.

Send one PUT with a known Content-Length, including zero. Limit chunks
to 64 KiB and hash them as they pass. A short read may yield more data
on the next call. Premature EOF, invalid chunks and local I/O failures
raise non-transient `UploadSourceError`. Preserve cancellation. Treat
mode as an integer from 0 through 0o777. Omission leaves permissions
to the target. Windows ignores mode.

For creation (201) and replacement (200), check the consumed byte count
and SHA-256 against the declared size and returned metadata. Reject an
inconsistent success with `ProtocolError`. Return a frozen `WriteResult`
with `info` (FileInfo), `created` and `sha256`. A second checksum request
would read the entire file again and might see a later replacement.

A failure can follow publication. Leave recovery to the caller, who
must control the destination and supply identical bytes and options
from the beginning on any retry. Never remove a destination on failure.

### Directory archives (Q87.4e)

Use `client.files.archive(path, *, include=(), exclude=())` for one
GET of an uncompressed tar (FILE-4, ADR 0032). Accept sequences of
strings, rejecting bare strings, binary sequences (even empty ones) and
unencodable values before sending.
Repeat each selector in order. The target evaluates patterns. An empty
include sequence selects the whole tree before exclusions.

Return an `ArchiveStream`, a context-managed single-reader iterator of
raw bytes in chunks of at most 64 KiB. Unlike a finite file read, an
archive can have no known size and cannot resume. Accept only a 200
`application/x-tar` response without ranges or transformation, framed
by a single valid Content-Length or chunked transfer coding. Consume
until urllib3 reports HTTP completion because a failure can follow the
tar end markers. An agent abort omits the final zero chunk. Once urllib3
recognizes a zero size it can accept EOF before the closing line or
trailers are complete. The agent sends no trailers.

Close on exhaustion, error or context exit. Closing early
abandons the transfer. Discard an interrupted archive and explicitly
restart from the beginning.

Buffering an entire tree would tie memory to its size. Returning bytes
incrementally leaves destination ownership, tar parsing, verification
of required members and extraction policy with the caller.

### Asynchronous supervision

An application can manage its own subprocesses and continue after
handling a local timeout. The controller enforces an overall deadline
on its own clock and can request a stop of the tracked workload within
the agent's containment boundary. An unreachable device may require
external recovery. The controller may also observe progress or operation
events from an append-only file. Delays and disconnections make timers
based on those events best effort. A missing completion event alone
cannot prove that an operation timed out.

This allows work to proceed without a permission round trip for every
subprocess. Synchronous grants would couple progress to connectivity
and require reconciliation after a lost grant. Leave event formats,
recovery and deadline policy to the application and controller. No
bidirectional application channel is required.

### Worker loss

Closing a connection or terminating a worker leaves remote process
management to explicit stop requests and agent deadlines. The framework
can stop admitting tasks, let siblings finish within their deadlines,
collect evidence and reboot before continuing. It verifies the new boot,
assignment, environment, pinned version and readiness. A reconnect alone
cannot establish recovery.

Keep scheduling, resource assignment and reboot policy in the framework.
Separate clients and labels confer no ownership. Every authenticated
client can manage every command ([ADR 0007](0007-every-authenticated-client-has-full-access.md)).

### Version checks and recovery

Expose the package version and `client.require_version(info, expected_version)`.
Compare the supplied release strings exactly without network access or
cached approval. Raise `VersionMismatchError` with both values on mismatch.
The framework checks fresh inspection before workspace preparation and
again after a transition. Normal test operations require the pinned
release. A matching version proves neither assignment nor continuity.
Bind new commands to the inspected instance ([ADR 0053](0053-serving-instance-identity.md)).
The shared development version cannot identify a release.

For the actual preceding and new controller pins, guarantee the following
in both directions, even if the controller skipped published releases.

| Purpose | Operations during a mismatch |
| --- | --- |
| Identify the target | Authenticate and inspect version, OS and architecture |
| Diagnose and stop work | List and look up processes, request stop, read captured stdout and stderr |
| Recover evidence | Stat, list and read files, including agent logs |
| Switch releases (M8) | Upload the selected binary with its checksum, request an idle switch and inspect the outcome |

Read the common fields, tolerate absent optional additions and ignore
unknown response fields. Identification can proceed without an instance
ID, but new work requires a valid inspected ID. Never silently drop requested
options. The guarantee excludes new commands, live following, archives,
checksums of arbitrary files, general writes and removal. It describes
tested interoperability. The client does not gate calls implicitly.

Exercise both clients against the opposite pin before rollout. Verify
the direct upgrade and rollback with retained state under
[ADR 0013](0013-self-update.md). The release pair policy leaves the
additive HTTP contract and state compatibility rules in force.

### Packaging and release

Declare `requires-python = ">=3.14"`. Initially test 3.14 and 3.15 on
Linux and Windows. Advance the two-minor support window after the
framework migrates and the new combination passes. Keep runtime
constraints separate from the locked uv development environment.
Use Ruff, strict mypy, pytest and a `py.typed` marker.

Derive the wheel and agent versions from one release identifier. Build
and test one pure Python wheel and promote those exact bytes to the
package index downstream. Publish the wheel without a source distribution.
Publish the executables separately because one controller serves multiple
target platforms.

| Target | Release artifact |
| --- | --- |
| Linux x86-64 | `remote-agent-linux-amd64` |
| Linux ARM64 | `remote-agent-linux-arm64` |
| Windows x86-64 | `remote-agent-windows-amd64.exe` |

Produce `manifest.json` with the release `version` and an `artifacts`
array. Each agent entry gives `os`, `arch`, `filename` and `sha256`.
Use the OS and architecture values from inspection. Include the wheel,
manifest and binaries in `SHA256SUMS`. Keep repository locations and
credentials out of the manifest and package.

Downstream CI assembles the controller with all target binaries. Check
the version, target coverage and digests before deployment. At job time
the framework selects a local binary for the target. M8 will accept the
binary and checksum without requiring package repository access.

### Release assembly (M10.1)

Use an explicit three-part version such as `1.2.3` or `1.2.3rc1` for
local assembly. Each number is decimal with no leading zeros. For a
tagged build, convert `v1.2.3` or `v1.2.3-rc.1` at the build boundary.
The public root Go module uses semantic version tags (ADR 0021).
Python normalizes prerelease spellings, so use the canonical Python
spelling for the wheel, manifest, agent and controller pin. Reject aliases
to avoid assigning multiple identities to one release. Keep development
versions in the checkout. Deriving a version from commit distance would
make the result depend on how much history the builder fetched.

Assemble from a clean checkout. Record the full Git commit as `revision`
in the manifest and verify each executable's embedded build settings
against that commit and its target. Stage the Python package separately
so the release version never changes workspace inputs. Write one complete
directory with a single writer. A local rehearsal creates no release or
deployment commitment. Promote the tested bytes together because a pin
must continue to name the same build (ADR 0013).

### Native qualification (M10.2a)

Run the installed-client suite against a private copy of the assembled
files. Take the expected version and the SHA-256 of `SHA256SUMS` from
the producer separately, and the revision from the clean checkout.
A replacement directory can be internally consistent. Rechecking its
own manifest alone cannot establish which build was selected.

Keep the normal development build path. Qualification requires both
delivered programs and never substitutes a source build. Use the same
wheel environment for the consumer and both examples, and check every
agent startup including replacements. Reuse the integration cases so
a smaller smoke test cannot drift from the supported workflows.
Require explicit passing results because a test filter can leave the
test command successful without exercising the candidate.

### Hosted qualification (M10.2b)

Build one candidate alongside development CI. Rebuilding on each host
would leave distribution of the same bytes untested. Keep development
tests independent so an assembly failure cannot hide platform failures.
Use the existing runner and Python pairings and check them at runtime.

Pass the artifact ID, revision, version and checksum file digest from
the producer. A retried consumer can have a different attempt number.
It must reuse the producer's files or fail if they have expired.
A full rerun creates a new candidate.

### Continuous publication (M10.3b)

Use the full history of the pushed commit and one version increment
per squash commit. A subject containing `(MAJOR)` or `(MINOR)` selects
that increment. Other commits increment the patch. Counting commits
since the last reachable release keeps successive candidates distinct
even when a release fails. Failures can leave gaps. The checkout keeps
its development version and pull requests use synthetic pins.

Only the publisher on main can write releases. After `check` passes,
validate the producer's artifact again, create its tag at the tested
commit and attach the six files to a GitHub release. An existing tag
can cause the release API to ignore the requested commit. Refuse tag
collisions and leave interrupted publication for manual inspection.
Enable immutable releases so a published pin continues to identify
the same bytes. Deployments with retained state still require the
[compatibility checklist](../state-compatibility.md).

### Clean installation (M10.4a)

Provide two standalone examples alongside the guide. Generate short-lived
credentials locally with the installed client's cryptography dependency.
Use separate ephemeral issuers for each direction of trust and discard
their signing keys. Shared example keys would authorize other installations.
Keep this evaluation setup separate from production provisioning and
from the six release assets.

Exercise the installed public API against a temporary delegated Linux
service on loopback. A short client read timeout loses a real submission
reply. Observe the process and a separate execution marker before repeating
the identical request against the same instance. A successful repeat alone
could have started the command for the first time.

### Hosted installation (M10.4b)

Dispatch a separate read-only workflow from main for one explicit stable
release tag. Test the attested native binary and wheel with freshly resolved
dependencies on each release target. Fetch just the standalone examples
from the workflow commit so fixes to the verification procedure can be
applied to an earlier release. Report both revisions. The normal CI matrix
qualifies candidates before publication. This exercise checks the operator
path after publication without a source checkout or a workspace lock.

Use native launch and teardown around the same public client checks.
Use the local Python interpreter for the commands because both roles
share one machine. Require confirmed cgroup cleanup on Linux. Windows
reports job object containment without a per-command cleanup field.
Check for surviving runners before removing the private directory.

## Alternatives considered

- A generated binding still needs custom streaming and recovery semantics.
  Publishing the example would also commit callers to its evidence policy.
- A flat namespace grows with every endpoint. Remote handles complicate
  reconstruction after a disconnect. Explicit IDs work across clients.
- Variadic command factories complicate passing an existing argument list.
  A single validated request also keeps mutable inputs out of retries.
- Async APIs and cancellation tokens add a second execution model or
  cooperative cancellation requirements to a process-based framework.
- Implicit version gates can prevent the very inspection and diagnostics
  needed to repair a mismatch. Testing every operation across arbitrary
  releases would exceed the supported deployment paths.
- Bundling binaries in the wheel ties distribution of target executables
  to installation of the controller's Python dependencies.

## Consequences

Exercise the installed wheel through the example and independently
cover operations outside its workflows against the
[HTTP contract](../../api/openapi.yaml). Compare the declared Python
coverage with OpenAPI operation IDs so a contract change prompts review.
The mapping identifies the public calls and consumer scenarios. Only
executing the installed wheel tests their behavior. Test type information
from a clean consumer environment.

Use a gated command to prove a shared client can inspect and stop
while submission waits for completion. Terminate a disposable Python
worker inside a live stream without running cleanup. Verify the surviving
worker can keep reading its own stream and reconcile the abandoned
command by ID. This exercises client lifetime independently of the
framework's choice of process manager. The [plan](../plan.md#supported-python-client)
tracks delivery. This decision defines no new agent endpoints.
