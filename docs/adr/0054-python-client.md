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
`logs`. Each call makes one attempt.
Return immutable snapshots. Take explicit process IDs so another client
can resume observation. Keep process deadlines separate from the wait
on a response and from transport timeouts. An expired wait can return a
running process.

Create a client inside each worker process. Never pass live connections
or pools across a process boundary. Threads may share a client. Open
streams and waits must leave independent requests such as stop and
inspection able to proceed. Give each stream one reader, explicit close
and context management. Close streams and the client deterministically.
Release connections on exhaustion and discard unread responses on
early close or failure. Closing a client can leave another thread blocked.

The [Python guide](../../python/README.md#integrate-with-a-test-framework)
covers worker coordination, request options and recovery examples.

### Example integration (Q87.2b)

Keep `inspect()` as the only public inspection call. The
[example CLI](0045-first-controller.md) preserves unknown fields and
distinguishes absence from JSON null. Reconstructing the document from
a snapshot loses information and a second request could reach another
agent. One private helper returns both the validated snapshot and the
original object from the same response. Keep the mutable document and
connection pool private.

Build the example and wheel from the same revision. Use public calls
elsewhere. The example verifies request IDs on lookup and owns retries,
source stability, partial files and evidence publication.

### Submission and observation

Build a frozen, keyword-only `StartRequest` with an explicit request ID
and the instance ID from verified inspection. Require exactly one of an
argument sequence and a script. Copy arguments, mappings and nested
options into immutable values so later mutation cannot change a replay.
Keep wait and inline output preferences outside the request fingerprint.
Defer a public serialization format.

After a [lost reply](../../python/README.md#recover-a-lost-response),
repeat the original request only if execution remains authorized and
[retention](0027-start-requests.md) still protects it. Never refresh
the instance ID. A later refusal or unsuccessful search cannot disprove
earlier execution. Once the process ID is known, use it for lookup.

### Communication failures (Q87.3c.1)

Classify [errors](../../python/README.md#errors) in the client so callers
need no knowledge of urllib3. Only the controller knows whether another
attempt is safe within the operation's deadline (PROC-2, REL-4).

Use `TransientTransportError` for timeouts, temporary DNS failures,
unreachable hosts or networks, refused or lost connections, premature
disconnects and unexpected TLS EOF. Exclude certificate failures, TLS
alerts, permanent DNS failures, recognized protocol violations and
unclassified failures. The HTTP reader can report a malformed chunk
header as a disconnect. On Windows the client can observe a
[connection abort](../experiments/2026-12-windows-untrusted-client.md)
before reading a TLS alert. Classification alone never authorizes replay.

Once an unexpected HTTP status is known, preserve it with the agent's
code and diagnostic in `AgentError` or report the status in
`ProtocolError`. A broken error body must never turn refusal into a
transient failure. For live requests read only bounded, unambiguous JSON
errors because a proxy can send an endless stream even on refusal.

### Process calls (Q87.3a)

Check the echoed request ID on start and process ID on lookup. Each wait
makes one bounded observation without extending the transport timeout.
Return nonzero exit, launch failure, timeout and interruption as process
data. Preserve additive outcome and interruption strings. Completion,
containment cleanup and evidence collection are independent observations.

### Independent capture observations (Q87.3c.2)

Decode each stream independently in every [process snapshot](../../python/README.md#understand-the-result)
(PROC-2, PROC-3, PROC-12). A missing or malformed capture must leave
acceptance, outcome and the other stream visible. Another request cannot
recreate that observation.

Distinguish no separate capture, valid capture and `InvalidOutput`.
Keep valid inline bytes and their continuation flag together, including
an empty prefix ([ADR 0043](0043-wait-and-output-on-start.md)).
For invalid output expose only a diagnostic and any independently valid
size. A shorter later read cannot erase that evidence. Reject invalid
identity, lifecycle or capture configuration as protocol errors,
including output for a merged or discarded stream.

### Process management (Q87.3b.1)

Expose [one page per call](../../python/README.md#manage-tracked-processes)
to bound work. A filtered scan can advance through an empty page.
Reject continuations that fail to advance ([ADR 0039](0039-process-list-in-pages.md)).
A [stop request](0031-stop-deadline-and-leftover-contract.md) preserves
the original grace period. The runner handles escalation to forced
termination. Natural exit can race the reply, so the caller decides
whether to wait or take broader recovery action. Preserve refusals and
missing records as errors.
[Removal](0030-removing-processes.md) deletes output and frees the request
ID, so evidence collection and recovery must finish first.

### Finite captured output (Q87.3b.2)

For [captured output](../../python/README.md#retrieve-captured-output)
and finite file reads, validate the boundary before delivering bytes.
Require HTTP 200, a single unencoded octet-stream representation, one
decimal Content-Length and no range or transfer encoding. Even a comma
in a media parameter can hide a second type. Ambiguity could corrupt
the [resume position](0028-output-by-offset.md).

Expose the absolute end before iteration and retain it after failure.
Deliver bounded binary chunks as available and report premature
disconnects as transport failures. Resume from bytes actually saved,
including any inline prefix. Remember the greatest observed end
separately across attempts because a surviving child can append after
completion and a shorter retry can hide missing output.

### Live captured output (Q87.5.1)

Open [framed output](../../python/README.md#follow-live-output) eagerly
even for a silent command (PROC-4, LOG-1, LOG-3, ADR 0046). Require a
heartbeat interval below the read inactivity timeout. Heartbeats show
stream health without advancing byte positions or proving command
progress. Validate contiguous offsets across arbitrary HTTP chunks and
skip unknown events with their bounded payloads.

Discard partial frames. A clean HTTP end inside a frame is a protocol
error. At a frame boundary still require HTTP completion as reported
by urllib3. For chunked streams and archives an agent abort omits the
final zero chunk. Once urllib3 recognizes a zero size, it can accept
EOF before the closing line or trailers finish. The agent sends no
trailers.

Allow another thread to cancel an open output or log stream. Keep the
connection out of reuse so socket shutdown cannot affect a later
request. On Windows shutdown can leave TLS blocked. Check cancellation
at short intervals below the buffered reader while preserving the
original inactivity deadline. Elsewhere socket shutdown wakes the reader.

Delivery, completion and cancellation race. Keep delivered events.
If cancellation wins, discard pending frames and raise
`StreamCancelledError` once on the pending or next read, then exhaust.
Repeated or late cancellation is harmless. Reader close can abandon
observation without another read. Neither close nor cancellation stops
the command. Cancellation cannot interrupt opening or caller code.

### Collect application logs (Q87.5.2.1)

Separate [baseline and collection](../../python/README.md#collect-application-logs)
so a baseline records individual file ends without reading history
(LOG-2 to LOG-4, ADR 0033). An unreadable wildcard directory can look
empty. Check for required files explicitly. Return a baseline only
on normal completion without reported errors. Preserve all reported
errors in a picklable `IncompleteBaselineError` because a partial cursor
risks counting history as new evidence.

Deliver each cursor with its immutable batch, even when empty. A failed
drain can change the cursor silently. Discard unfinished groups on
interruption. Only a final cursor and clean HTTP end complete collection.
A busy writer can prevent completion, so the caller sets an overall
deadline. Commit each batch with its opaque cursor and resume explicitly
on the same target and paths. Reject empty cursors because they restart
collection. Never reset a refused cursor automatically.

Validate offsets and lifecycle by response-local file number. Two files
can share a path during rotation and a numbered error can precede more
reads or silent retirement. Bound payloads, headers, event count and
retained file state to contain repeated errors. Count skipped frames
toward [decoder limits](../../python/README.md#account-for-known-gaps).
Apply group limits across the whole baseline because it returns one
result. Reject malformed streams and exceeded limits as protocol errors.

### Follow application logs continuously (Q87.5.2.2)

[Continuous follow](../../python/README.md#follow-application-logs-continuously)
shares batch validation and cancellation with collection but has no
normal end (LOG-2 to LOG-4, ADRs 0033 and 0046). Opening confirms
acceptance while the first scan may still be pending. Even clean HTTP
completion after a cursor raises `ProtocolError`. A disconnect or timeout
is transient. Completed batches survive both failures.

Keep scheduling, backpressure and record interpretation in the controller.
Checkpoint raw bytes or partial records because batches can split a UTF-8
character. Command completion leaves follow active. Before final collection
from the committed cursor, cancel and join a reader that writes evidence.
A sole coordinator that discards late messages can switch without joining
([ADR 0045](0045-first-controller.md)). Give final collection its own deadline.

### File inspection (Q87.4a)

Send target paths as strings to avoid applying local path rules. Keep
the agent's cleaned paths and exact UTC timestamp text because datetime
conversion can lose sub-microsecond precision (FILE-1, OPS-8).
[Space and metadata](../../python/README.md#inspect-files-and-available-space)
are independent observations. Capacity reserves nothing. A checksum
carries its own byte count because a separate stat can observe another
revision. Allow a per-request read timeout for long hashes without
changing concurrent calls or requiring another TLS connection.

Stat, checksum and upload replies can authorize evidence publication or
confirm replacement. Require a single unencoded JSON success response
of at most 1 MiB before trusting even a matching digest.

### Directory management (Q87.4b)

Leave traversal and [workspace creation](../../python/README.md#prepare-a-workspace-and-collect-evidence)
to the target (FILE-1, FILE-3, FILE-5, ADR 0032). Require 201 for exclusive
creation. A preliminary check races another creator and a conflict after
a lost reply cannot establish ownership.

Validate the entire bounded listing before exposing entries. Truncation
invalidates the document, while a reported nested read error leaves
other entries usable and marks the listing incomplete. Suppress only
explicitly allowed 404 `file_not_found` on removal. A partial removal
can leave a tree where a retry could delete newly created files.

### Finite file reads (Q87.4c)

Use the same bounded stream and offset rules as finite captured output
(FILE-1, FILE-2, ADR 0032). The length at open bounds delivery without
identifying or freezing the source. A separate stat or checksum adds work
without making the transfer atomic. The caller owns source stability,
[resume and verification](../../python/README.md#resume-a-file-download),
persistence and publication. Only part of the last chunk may have reached
the destination.

### Verified uploads (Q87.4d)

[Upload](../../python/README.md#upload-a-file) bytes or a declared length
from the current position of a caller-owned binary reader (FILE-1, FILE-2,
ADR 0032). Send one known-length PUT, including for an empty file.
Hash bounded chunks as they pass. Allow short reads, preserve cancellation
and classify premature EOF, invalid chunks and local I/O failures as
non-transient source errors. Even an HTTP-backed reader can fail
independently of the agent connection.

For creation and replacement verify consumption, size and SHA-256
against the success metadata. A second checksum would reread the file
and could see a later replacement. A failure can follow publication.
Never remove the destination on failure. A retry requires control of
the destination and identical bytes and options from the beginning.

### Directory archives (Q87.4e)

Send ordered selectors for target evaluation. Empty includes select the
whole tree before exclusions. Stream [uncompressed tar](../../python/README.md#collect-a-directory-archive)
in bounded chunks because tree size may be unknown (FILE-4, ADR 0032).
Require HTTP 200 and untransformed `application/x-tar` without ranges,
with a single length or chunked framing. Require HTTP completion even
after tar end markers because a transfer can still fail. Discard an
interrupted archive and restart from the beginning. The caller owns
storage, member verification and extraction policy.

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

Expose the package version. Compare an inspection snapshot with the
supplied pin exactly, without network access or cached approval. Report
both values on mismatch. The client never gates calls implicitly.
The framework requires the pinned release for normal work and checks
fresh inspection before workspace preparation and after transitions.
The shared development version cannot identify a release. Even a matching
pin proves neither assignment nor continuity. Bind new commands to the
[inspected instance](0053-serving-instance-identity.md).

Require interoperability in **both directions** between the actual
previous and new controller pins, including when the controller skipped
published releases. The shipped operations in scope during mismatch are

- authentication and inspection of version, OS and architecture, even
  when an instance ID is absent
- process listing, lookup, stop and finite stdout and stderr reads
- file stat, listing and finite reads, including agent logs.

Read common fields, tolerate absent optional additions and ignore unknown
response fields. Never silently drop requested options. The guarantee
excludes new commands, live following, archives, arbitrary file checksums,
general writes and removal.

[M8](../plan.md#m8-self-update) will add release operations under
`releases` for binary upload with checksum, idle switch and outcome
inspection. Before rollout, exercise each client against the opposite
agent and verify direct upgrade and rollback with retained state
([ADR 0013](0013-self-update.md)). This release-pair testing remains
planned. Matching-version CI cannot establish it. The additive HTTP
contract and state compatibility rules still apply.

### Packaging and release

Require Python 3.14 or later. Test 3.14 and 3.15 on Linux and Windows
in the [CI pairings](../../.github/workflows/ci.yml). Advance the
two-minor window after framework migration and successful qualification.
Keep runtime constraints separate from the locked uv development
environment. Ship `py.typed` and use Ruff, strict mypy and pytest.

One release pin names one pure Python wheel and separate executables
because a controller serves multiple target platforms. Publish no source
distribution. The [manifest and checksums](../release.md#check-the-result)
let downstream CI verify the version, target coverage and digests before
assembling the controller with all binaries. Keep repository locations
and credentials out of the package and manifest. Select a local binary
by inspected OS and architecture so M8 needs no repository access on
the target. Any downstream index promotion must preserve the exact
qualified wheel bytes. Wider distribution remains open under
[Q20](../design.md#6-open-questions).

### Release assembly (M10.1)

[Assemble](../release.md#assemble-a-release-candidate) from one clean
revision. Convert Go semantic tags to canonical Python version spelling
once at the build boundary. Reject aliases so the wheel, manifest,
agent and controller agree even for prereleases. Keep development
versions in the checkout. A version derived from commit distance alone
could depend on the history fetched.

Stage the wheel separately to preserve workspace inputs. Check embedded
executable revisions and targets before a single writer moves the
complete directory into place. Local rehearsal makes no deployment
commitment.

### Native qualification (M10.2a)

[Qualify](../release.md#qualify-a-candidate-on-one-host) a private copy
against an independently supplied version, revision and digest of
`SHA256SUMS`. A replacement directory can be internally consistent.
Verify the installed wheel's origin and every agent start, including
replacements. Never substitute a source build for either artifact.
Use the installed-client suite with one wheel for the consumer and both
examples to avoid a smaller smoke test drifting from supported workflows.
Require explicit passes because a filtered or skipped test can exit
successfully. Each pass covers only that host and interpreter.

### Hosted qualification (M10.2b)

Transfer [one candidate](../release.md#hosted-qualification) across
the four Linux and Windows jobs. Check native target and interpreter
at runtime. Separate development tests so assembly failure cannot hide
platform failures. Bind retries to the producer's artifact ID and inputs
because job attempt numbers can differ. Expiry requires fresh assembly
and qualification.

### Continuous publication (M10.3b)

[Version increments](../release.md#publish-from-main) use full history
and count each squash commit since the last reachable release. Failed
builds can leave gaps without reusing pins. Pull requests use synthetic
pins. Only the publisher on main can write releases.

After `check` passes, revalidate the qualified candidate and reserve
its tag at the tested commit. An existing tag can cause the release API
to ignore the requested commit. Refuse collisions and inspect interrupted
publication before retrying. Keep releases immutable and verify the tag
and all six files separately because CI qualification cannot establish
publication. Retained deployments also require the
[state compatibility checklist](../state-compatibility.md).

### Clean installation (M10.4a)

Keep the [standalone examples](../installation.md) separate from release
assets and production provisioning. Generate short-lived credentials
locally with independent ephemeral issuers and discard their signing
keys. Shared keys would authorize other installations.

Exercise the public client over loopback. Lose a real submission reply
through a short read timeout. Observe the process and an independent
execution marker before repeating the identical request against the
same instance. A successful replay alone could be the first execution.

### Hosted installation (M10.4b)

A separate [read-only workflow](../installation.md#verify-a-release-in-actions)
runs from main against an explicit stable release on each target.
Verify the published native binary and wheel and resolve dependencies
afresh without a checkout or workspace lock. Fetch examples from the
workflow commit so verification fixes can apply to older releases.
Report the release tag and workflow revision.

Use the local interpreter for commands because both roles share a host.
Require confirmed cleanup on delegated Linux. Windows reports job object
containment without per-command cleanup status. Check for survivors
before removing the private directory.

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
