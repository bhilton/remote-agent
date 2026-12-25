# Framework API review tracker

This review informs Q87 (Python client) and Q98 (supported release pairs) in
[the design](design.md). It records evidence and recommendations. Changes
to requirements, endpoints and client interfaces need separate decisions.

| Work | Status | Evidence or next action |
| --- | --- | --- |
| Test lifecycle | M7.25 exclusive workspace exercised, clean pending M7.20 | [Portable workflow](#running-a-suite-and-keeping-evidence) |
| Directory preparation | Q90 exclusive creation implemented in M7.18, cleanup on hold | [M7.19 traversal results and Windows 10 checks](experiments/2026-12-directory-traversal.md) |
| Individual file operations | Q91 implemented in M7.17 | [Upload options and failure behavior](#individual-uploads-q91) |
| Bulk staging | Q92 settled, bulk API deferred | [Transfer options](#bulk-staging-q92) and [120 measured samples](experiments/2026-12-framework-staging.md#results) |
| Process execution and readiness | Q93 settled, framework owns readiness | [Readiness signals and early exit](#application-readiness-q93) |
| Live logs | Q94 implemented in M7.21 | [Baseline cost and stale readiness](#log-starting-position-q94) |
| Artifact collection and recovery | Q95 implemented in M7.22 | [Collection choices and recovery](#artifact-collection-and-recovery-q95) |
| Target inspection | Q96 implemented in M7.23 and M7.24 | [Target facts and pre-test checks](#target-inspection-q96) |
| Compatibility review | Q97 and Q98 settled, M8 validation pending | [Mixed versions](#mixed-version-compatibility-q97) and [contract clarifications](#compatibility-checks-before-implementation) |
| Platform validation | Open | Windows locking, junctions and inherited permissions need target evidence. |

## Review outcome

Q89 through Q98 are settled. The [implementation checklist](plan.md#framework-api-changes-before-windows-10)
tracks M7.17 through M7.25, starting with opt-in upload parent creation.
For each change of controller pin, M8 must exercise the actual pair in both directions. For example, a move from 1.4 to 1.8 must
allow a direct return to 1.4 even if 1.5 through 1.7 were never deployed.
The guarantee does not extend to arbitrary historical downgrades.

## Proposed client experience

The examples below are design sketches. See [ADR 0054](adr/0054-python-client.md)
for the agreed Python interface and the [plan](plan.md#supported-python-client)
for implementation status. The [example controller](../examples/controller/README.md)
does not implement these calls. The framework supplies an assigned absolute
path, builds paths with the target OS rules and retains its attempt record
outside the target.

```python
agent.mkdir(attempt, clean=True)

agent.mkdir(attempt / "input" / "empty")
agent.mkdir(attempt / "results")
agent.upload(config, attempt / "input" / "suite.json")
agent.upload(runner, attempt / "runner", mode=0o755)
```

This example assumes a Unix target and a workspace that may be reused.
Collect prior evidence and stop writers before the first call. Use
`exclusive=True` instead of `clean=True` when a collision must fail.
Keep cleanup outside the upload retry loop.

### File and directory calls

| Proposed call or option | Implementation and failure behavior | Recommendation |
| --- | --- | --- |
| `mkdir(path)` | Return metadata and the created flag. Parents are always created as needed. Existing contents survive. | Expose directly. A `parents=False` precheck would race. Use `exclusive=True` to detect a stale workspace. |
| `remove(path, recursive=False, missing_ok=False)` | Return success for a missing path only on explicit opt-in and the specific `file_not_found` code. On Windows an intermediate regular file can produce this code too. | Keep strict defaults. If parent structure matters, verify it separately. Never suppress permission or sharing failures. |
| `mkdir(path, clean=True)` | Create missing directories or remove children in place under controller ownership. | One explicit setup request. Keep upload retries independent. |
| `upload(source, path, mode=None)` | Stream a PUT and expose metadata, digest and creation status. Preserve the distinction between omitted mode and zero. | Start with existing-parent semantics. Q91 allows opt-in parent creation in the same PUT. It may leave directories after failure. |
| Skip unchanged files | A remote checksum costs a read and a request. Matching bytes say nothing about required permission changes. | Let the framework use a trusted manifest only while it controls the tree. Do not infer equality from size and time. |
| Refuse overwrite | Stat followed by PUT can still replace an intervening file. | Avoid promising this until a workload requires a conditional write. See Q83. |
| `list_files(path, recursive=False)` | The wire response streams one JSON document. A nested error means an incomplete subtree. A broken document invalidates the listing. | Surface errors and require a complete listing before using it to authorize cleanup. |
| `read_file(path, offset=0)`, `checksum(path)`, `archive(path)` | Offer streaming reads and expose offset and digest. HTTP also offers a single byte range. | Let callers choose a bounded read or resume a stable file. Keep optional verification separate (Q80, Q82). |

### Bulk staging (Q92)

**Decision.** Use ordinary file uploads for occasional directory
trees. The framework can enumerate the inputs, preserve their relative
paths and explicitly create empty directories. Use `create_parents=true`
for each file that needs missing parent directories.
Keep cleanup separate from transfer retries and block launch after any
incomplete upload.

Defer both a native archive upload and a supported `upload_tree` helper.
Revisit a client helper if multiple callers duplicate the traversal logic.
Revisit the HTTP contract if representative staging exceeds a real setup
budget and the target cannot use a suitable extractor. FILE-3 and FILE-4
still cover pulling trees and downloading archives.

**Transfer choices**

| Method | Where it fits | Constraint |
| --- | --- | --- |
| Bounded concurrent PUTs with Q91 | Small sets, known changes, populated destinations | One PUT per file plus mkdir for empty directories. Each PUT retains its replacement and digest guarantees. |
| Controller-built tar and tracked extraction | Many files in an isolated empty destination with a known extractor | Requires scratch space and a compatible tool. Check the tracked outcome. The archive digest does not verify each extracted file. |
| Agent accepts a streamed tree | Candidate if large sets must work without target tools | Needs a new contract for path containment, collisions, metadata, partial writes and interrupted streams. |

The [local experiment](experiments/2026-12-framework-staging.md) measured
1,000 small files at a median 5.71 seconds with four connections and
0.166 seconds using a trusted tar and tracked extraction. That comparison
used a system extractor with different durability guarantees. It gives no
timing for a native endpoint or evidence that a typical run needs one.

### Individual uploads (Q91)

Proposed Python calls for a configuration file and a Unix executable follow.

```python
agent.upload(config, attempt / "input" / "suite.json", create_parents=True)
runner_info = agent.upload(runner, attempt / "runner", mode=0o755)
```

**Decision.** [ADR 0032](adr/0032-file-access.md) specifies an optional
boolean query parameter for uploads. M7.17 implements it in the agent
and the Go client through `WriteFileOptions.CreateParents`.
The Python client would send one request with the file bytes as its body.

```http
PUT /v1/files/content?path=/tests/run/input/suite.json&create_parents=true
Content-Type: application/octet-stream
```

Omit the parameter by default. This preserves the missing-parent error
that can expose a misspelled workspace. The current [query parser](../internal/server/query.go)
rejects unknown parameters, so even sending an explicit false would break
ordinary uploads to an agent without the extension.

| Situation | Behavior |
| --- | --- |
| Option omitted or false | Require an existing parent. |
| True, missing ancestors | Create missing directories using ordinary mkdir rules, then write the file. |
| True, parent already present | Preserve the directory, permissions and siblings. Never clean or claim it. |
| A parent is a regular file | Return the existing platform-specific file error. Do not replace the obstruction. |
| Body interrupted before replacement | Keep the destination unchanged. Created directories may remain. |

Validate the absolute destination path, mode and query parameters before
creating directories. Derive the parent on the target. The upload mode
applies only to the file. Use the same temporary file and rename as other
uploads. Avoid rolling back directories because another upload may already
be using them. Return 201 for file creation or 200 for replacement, with
the existing metadata and digest.

A controller that needs empty directories or a clean workspace still calls
mkdir explicitly. For a single nested file the option saves one
round trip compared with always calling mkdir first. It needs no preliminary
stat and avoids repeating the upload body after a missing-parent failure.

**Result and verification.** Return creation status, file metadata and
SHA-256. The framework can hash the bytes as it sends them and compare
the size and digest without another remote read, as the
[example controller](../examples/controller/transfers.py) does. A mismatch
blocks launch. It does not roll back the replacement. Leave automatic
retries and verification policy with the caller (ADR 0021).

**Replacement policy.** Use existing create-or-replace semantics.
A directory destination fails. Uploading to a link to a regular file
replaces the link. Omitted mode preserves existing permission bits or
defaults to `0644` for a new Unix file. Explicit zero must reach the server
as `0000`. Windows ignores mode. Defer conditional creation and skipping
unchanged content until a workload needs them. A stat cannot enforce a
no-overwrite guarantee, and comparing content alone misses mode changes.

**M7.17 checks.** Verify a single PUT creates several missing
levels and a zero-byte file. Repeat with a sibling sentinel and concurrent
uploads sharing a new parent. Check omitted and false options, invalid
mode before creation, an obstructed parent, interrupted content, Unix
executable bits and Windows paths. A lost reply must never trigger cleanup
or an automatic resend (Q83).

### Directory decision (Q90)

[ADR 0032](adr/0032-file-access.md) records the agreed extension to
`POST /v1/files/mkdir?path=/tests/run` for FILE-5. M7.18 implements
`exclusive`. The agent rejects `clean` until M7.20. All three variants
create missing parents and return the existing file metadata shape.

| Intent | Python sketch | JSON body | Missing directory | Existing directory |
| --- | --- | --- | --- | --- |
| Ensure present | `agent.mkdir(path)` | Omitted or `{}` | 201 | 200, keep contents |
| Require a fresh name | `agent.mkdir(path, exclusive=True)` | `{"exclusive":true}` | 201 | 409, leave untouched |
| Ensure empty | `agent.mkdir(path, clean=True)` | `{"clean":true}` | 201 | 200, empty in place |

Both options default to false. Reject both true together with 400
`invalid_request` before any filesystem change. Keep options in the JSON
body so agents that reject unknown fields fail explicitly. Never fall back
to ordinary mkdir if the requested behavior is unsupported.

**Common setup path.** One round trip covers both first use and reuse.
There is no preliminary client stat, list or delete. The server still
has to visit the contents. Only a missing directory gets normal creation
permissions. If a caller needs a new directory object with newly inherited
permissions, explicit removal and creation remain available.

**Fresh creation.** Create missing parents normally. Use a single exclusive
filesystem create for the last component. If any entry occupies that name,
including a dangling link, return 409 `already_exists` and leave
it untouched. A prior stat followed by recursive mkdir allows two winners.
Parent creation can survive failure. Creation does not lease the path.
After a lost response, a conflict cannot establish who created the directory.
Choose another attempt name or reconcile ownership outside the agent.

**Clean an existing directory.** Remove every child,
including hidden entries and nested trees. Leave the directory object,
owner, group, mode and access control list intact. Contents changing can
change directory timestamps. Never delete and recreate the root or change
its permissions to force cleanup. A regular file means 409
`not_a_directory` and must survive unchanged.

**Traversal for clean requests.** Reject filesystem roots, including drive and share roots.
Reject a linked directory as the requested root. Do not traverse child
symlinks or junctions. Remove only the link where that can be done safely.
Refuse unsupported redirections or mount crossings before descending into
them. Validate the treatment of intermediate links, mount points and Windows
reparse points on each target before shipping.
A lexical root check alone cannot establish where a path leads.

**Failure and coordination.** The framework must retain exclusive control
of the assigned tree and stop writers. Fail on the first removal error
using the existing file error mapping, including `permission_denied` and
`file_in_use`. Some children may already be gone. Never report success
after an incomplete pass. A confirmed failure can be retried after fixing
the cause while still in cleanup. If the response is lost, stop staging
until the original operation is known to have ended. An empty listing
alone cannot establish that. An automatic retry or a delayed first request
could erase new inputs. If the framework cannot establish completion, leave
the path out of service.

**When would a separate empty operation help?** If a missing directory
means provisioning failed, creating it could hide missing permissions.
Defer a strict existing-only operation until a workload requires that
failure. Ordinary mkdir remains repeatable after staging. Clean requests
must never be replayed after staging begins.

**Verified in M7.18.** Two requests from one controller race to create the
same directory with missing parents. Exactly one succeeds. Conflicts leave
files, directories, symlinks and dangling links untouched. Ordinary mkdir
keeps existing contents.

**Acceptance cases for cleanup**

- Run the same clean request first with missing parents, then with stale
  content and again on the empty directory. Expect 201, 200 and 200.
  Check that contradictory flags fail before parent creation and a clean
  request over a regular file leaves its bytes untouched.
- Compare directory identity and permissions before and after removing
  hidden files, read-only fixtures where removable, nested directories and
  empty directories. Verify effective access and ACLs on Windows.
- Exercise missing and wrong-type paths, filesystem roots, linked roots,
  intermediate redirections, child links, junctions and mount boundaries
  with an untouched external sentinel. Use disposable fixtures.
- Block a child removal, verify a non-success response and no launch,
  then release it and retry. Drop a response while cleanup is still active
  and verify the controller does not stage or replay during uncertainty.

## Running a suite and keeping evidence

The portable `TestFrameworkWorkflow` runs through the Go client in
developer mode and over mutual TLS. It inspects the target, creates an
exclusive workspace and uploads a nested input. A cursor on a retained
log separates stale readiness from a fresh marker. The controller saves
a nonzero exit outcome before collecting the filtered archive and
resuming a separate download. It checks the evidence before removing
the workspace and verifies that the retained log survives.

The [lifecycle trial](review-2026-12-framework-api.md#framework-trial)
exercised the main path. These are the interfaces and failure cases to
preserve in a supported client under [ADR 0021](adr/0021-repository-layout-and-client.md).

| Framework task | Client responsibility | Framework responsibility |
| --- | --- | --- |
| Inspect the target | Read version, OS release, architecture, boot ID, boot mode, account, elevation and startup paths from `GET /v1/agent`. | Check assignment separately. Use the space query on the destination volume and tracked probes for required tools. A space check cannot reserve space. Handle `disk_full` during staging. |
| Launch a short probe | Offer start with a bounded wait and optional inline output. Return process state and output completeness. | Check `outcome` and exit code. An HTTP success can carry `start_failed`. |
| Supervise a suite | Expose command deadline, wait duration and transport timeout independently. Return a still-running process when a wait expires. | Persist request and process IDs. Stop and wait on cancellation. Record the verdict before fetching missing output (Q86). |
| Wait for a service | Offer process lookup and resumable output and file streams. | Track the helper separately. Race a bounded application probe against early exit. A readiness marker in a shared log can belong to another run. |
| Collect results | Report incomplete transfers, per-directory errors and stream positions. | Check required names against expected outputs, retain incomplete attempts and clean only after durable collection. |
| Recover after a disconnect | Expose structured errors and continuation tokens. Iterate through empty pages while `next` exists. | Verify target continuity and retention before repeating a start. A missing record cannot prove the command never ran. |

### Application readiness (Q93)

**Decision.** The framework owns readiness criteria ([ADR 0021](adr/0021-repository-layout-and-client.md)). The
[process contract](../api/openapi.yaml) reports whether a command started
and how it ended. A service may still be loading data after it starts.
Use a separate startup deadline so a service that becomes ready can keep
running for the full test.

| Signal used by the test | Existing approach | Failure to guard against |
| --- | --- | --- |
| An application request succeeds | Probe from the controller when reachable. For a local-only service, run a bounded tracked check on the target. | A previous instance can answer on the same port. Check an instance identifier where available. |
| A startup message appears | Follow captured stdout or stderr for this process. For a shared application log, take a cursor before launch. | The [trial](review-2026-12-framework-api.md#framework-trial) returned an old readiness line even though the helper exited with code 7. |
| A marker file appears | Use a path unique to the attempt. Check its contents if the application writes it incrementally. | An existing or incomplete file can pass a simple existence check. |
| A desktop window is usable | Use an application-specific check in the relevant desktop session if one exists. | A process ID alone says nothing about whether the window can accept input. |

For a helper expected to stay alive, start it as a tracked foreground
command and retain its ID. Observe the readiness signal alongside a
bounded `wait=finished` request. Fail setup on an early finish, even an
exit with code zero. If the signal arrives first, check for an already
recorded exit before launching dependent work and keep watching the helper
during the test. A successful check cannot guarantee future liveness.

When startup times out, preserve diagnostics, ask the helper to stop and
wait for its outcome before reusing the workspace. A wait expiring does
not stop the process. Distinguish an unreachable agent from an application
that failed its check. A launcher that intentionally exits after handing
off to another process needs separate treatment because the tracked command
may end before the application is ready.

### Log starting position (Q94)

Some applications append to one log throughout many sub-cases. A message
such as “completed” can recur in every case. Choose the starting position
before triggering the action, since a response may arrive immediately.

**One continuous observer.** Keep following across cases. Save the last
committed cursor for reconnects. Use a case identifier or a start marker
to associate later messages with the right case. A cursor can lag behind
the file when data is queued. For serialized cases without identifiers,
a controller can drain from its saved cursor with `once=true` before the
next action if the previous writer has finished. This reads only the
remaining bytes. A late write from the previous case can still match.

**Independent observer.** A test attaching to a long-lived application may
have no saved cursor and need only the next case's messages. The current
choices are as follows.

| Source | Starting position |
| --- | --- |
| Captured stdout or stderr of a new tracked process | Read from offset zero, even if the process emitted the message before the controller connected. |
| A new log unique to this attempt | Follow from the beginning. The file can appear after following starts. |
| An existing append-only log | Request `once=true&start=end` before launch. Wait for normal completion without errors. Save the final cursor, launch, then follow with that cursor and the same paths. |

A framework matcher should retain partial lines across chunks of the same
stream and avoid joining fragments from different files or across a
truncation. Test an old matching line, a message split across frames and a
message written immediately at startup. An interruption before a cursor
must not commit a match from the incomplete group.

Captured stdout and stderr resume by byte offset. With heartbeats enabled,
commit only complete data frames. A line iterator also needs to handle
partial lines and multibyte characters across frames. Keep byte access
available for binary output. For application logs commit a group only with
its cursor and surface loss, truncation and read errors. See
[ADR 0046](adr/0046-live-stream-heartbeats.md).

**Decision for LOG-2 to LOG-4.** An initial `once=true` on a 1 GiB
append-only log transfers 1 GiB plus framing. Q94 adds a one-shot request
for skipping history. M7.21 exposes it through `FollowOptions.StartAtEnd`.

```http
GET /v1/follow?path=/logs/application.log&once=true&start=end
```

- Return a normal final cursor without historical data frames. Use the
  observed end of each existing file, retaining the identity and trailing
  checksum required by [ADR 0033](adr/0033-following-files.md). Observations
  across files do not form an atomic snapshot.
- Require `once=true` and reject a supplied cursor with `start=end`.
  Leave ordinary follow and resume unchanged. Surface any file errors
  before the controller treats the baseline as usable.
- Wait for successful completion before triggering the case. Resume with
  the returned cursor and the same paths. New files, including replacements
  after rotation, start at byte zero. On reconnect use the last committed
  cursor. Repeating `start=end` could discard the message being awaited.
- The M7.21 acceptance cases cover an old matching line, a write between
  the checkpoint and resume, initial absence, rotation, truncation and
  restart. A delayed line from an earlier case still reaches the observer.
  The framework owns attribution.

### Artifact collection and recovery (Q95)

**Recommendation.** Persist the process outcome first. Let the framework
decide which evidence is required for that outcome. A missing results file
can make collection incomplete even when the test exited successfully.
An optional dump that was never produced should not block cleanup.

| What the framework needs | Available calls | Recovery |
| --- | --- | --- |
| Known result files or a large dump | GET `/v1/files/content` for each path | Resume a stable file at the retained byte count. Optionally verify the entire local file against `/v1/files/checksum`. |
| Every file in a stable results directory | GET `/v1/files/archive` | Restart an interrupted tar. Check that required members are present before marking collection complete. |
| A few files scattered through a tree | GET `/v1/files/list?recursive=true` with the root path, filter locally and fetch selected files | Check nested listing errors. Retain completed files and retry only missing or incomplete transfers. |

For example, if a results directory contains a small verdict, several
logs and a large dump, fetch the verdict first. Download the dump separately
so it can resume. A whole-directory tar would include the dump again.
If the producer can place the small artifacts in their own directory,
archive that subtree instead.

The [framework trial](review-2026-12-framework-api.md#framework-trial)
resumed a 4 MiB synthetic dump and verified the bytes. The
[example controller](../examples/controller/README.md#standalone-file-transfers)
keeps partial files across invocations. Size and modification time alone
cannot prove that a source is unchanged (Q80, Q82). Retain the assigned
workspace until required evidence is stored, or explicitly record a
collection failure before any policy-driven disposal.

**FILE-4 decision.** [ADR 0032](adr/0032-file-access.md) specifies one
archive root and repeatable query parameters on `GET /v1/files/archive`.
M7.22 exposes `ArchiveDirectoryWithOptions` in Go. The Python sketch
combines all three selections.

```python
agent.download_tree(
    remote=attempt,
    local=artifacts,
    include=["logs/**", "results.xml", "screenshots/**/*.png"],
    exclude=["**/*.dmp"],
)
```

The agent streams one uncompressed tar and keeps relative names. This
saves a recursive listing and individual GETs for selected files compared
with client filtering. For example, collecting the log tree and 30 known
files elsewhere takes 31 requests using one tar and 30 GETs. A
filtered archive takes one. This is a request count, not a timing result.
A broad wildcard can still require walking the whole tree.

| Selection rule | Agreed behavior |
| --- | --- |
| No filters | Preserve the existing whole-directory response. |
| Patterns | Match relative archive names using `/` even on Windows. Use case-sensitive matching against the stored name. Support `*`, `?` and character classes within one component. A whole `**` component matches zero or more components. |
| Directories | `logs/**` selects the directory and its descendants, including empty directories. Match a directory name alone only as an entry. Keep the parent paths of selected members. |
| Combination | Any include can select an entry. Without includes start with all entries. Exclusions win and excluded directories prune their subtrees. Emit overlapping matches once. |
| Invalid input | Reject malformed, empty, absolute and parent-traversing patterns and backslashes before streaming. A pattern selects archive entries and is never opened as a filesystem path. |
| Links | Keep existing archive semantics. Store selected child links as links without traversing their targets. |
| No matches | Return a valid empty tar for an existing root. A missing archive root still fails. Treat a literal include as a selector, with the framework checking required names. |

**Failure and retry.** Do not open excluded file contents. Surface failures
reading selected files or directories needed for selection. Once streaming
has started, abort a broken transfer as for ordinary archives. Check
required files against the received members before marking the collection
complete. Extract into a fresh local staging directory with safe path and
link handling so stale results cannot satisfy that check. Retry an
interrupted archive from the beginning. Fetch large dumps separately by
offset. Use separate requests for unrelated roots rather than broadening
the archive root to a filesystem root.

**M7.22 checks.** The acceptance cases compare member names and bytes
with a stable fixture, including root-level and nested matches, duplicate
basenames, overlapping patterns, empty directories and links. They check
unfiltered downloads, missing matches and invalid requests. On Unix an
ordinary account verifies that excluded unreadable subtrees are skipped
and required read failures interrupt the transfer. The framework checks
required verdicts before publishing results.

### Target inspection (Q96)

[ADR 0050](adr/0050-target-inspection.md) records the OPS-8 decision.
M7.23 reports the startup context. Treat a missing observation as
unknown, including on older agents. A known `false` for `elevated` means a
non-elevated Windows token or a nonzero Unix effective UID. Check access
separately. Keep detailed inventory in the framework.

| Operation | Checks for implementation |
| --- | --- |
| `GET /v1/agent` | Compare `user`, `elevated`, `cwd` and `temp_dir` with a tracked child using defaults. Exercise a service account and an explicit command directory. Distinguish false from unavailable elevation. Confirm the OS release describes the running environment during recovery. |
| `GET /v1/files/space` | Query the workspace and reported `state_dir` on separate volumes. Check current values against the OS under the same account. Distinguish zero available bytes from lookup failure. |

M7.24 returns `total_bytes` and `available_bytes` as reported to the agent
account. Quotas can affect both. A successful zero is distinct from an
error. The [full-volume fixture](experiments/2026-12-ubuntu-full-state.md)
checks that the query works when the agent cannot create a process record.

## Mixed-version compatibility (Q97)

[ADR 0012](adr/0012-http-api.md) makes additions to `/v1` compatible by
preserving existing meanings. [ADR 0021](adr/0021-repository-layout-and-client.md)
places that promise at first release. A newer controller still needs to
know what an older agent can do.

A manual developer-mode loopback trial on macOS ARM64 at `8c5b2c8` sent
each agreed extension separately to the current binary. The scratch file
kept its original bytes after the requests.

| Extension | Observed response |
| --- | --- |
| Q90 mkdir with `clean` or `exclusive` | 400 `invalid_request` for each |
| Q91 PUT with `create_parents` | 400 `invalid_request` |
| Q94 follow with `once=true&start=end` | 400 `invalid_request` |
| Q95 archive with `include` or `exclude` | 400 `invalid_request` for each |
| Q96 inspection | Agent info returned its seven existing fields. The space route returned 404 `not_found`. |

### Controller-pinned releases

**Decision.** Keep the controller responsible for selecting the release
and supplying the matching binary for each OS and architecture. Keep the
agent responsible for local verification, switching and automatic fallback
as decided in [ADR 0013](adr/0013-self-update.md). This gives the controller
two distinct compatibility obligations.

| Phase | Compatibility needed |
| --- | --- |
| Connect and update | Retain the ability to connect and authenticate, read the existing version, OS and architecture, upload a binary with its checksum, request a switch and inspect its outcome on supported source releases in both directions. |
| Run tests | Require the pinned release before workspace preparation. Use its normal API without negotiating each optional feature. |

The update calls in the [API draft](api.md) are planned for M8. Only
`GET /v1/agent` exists in this sequence today. Read the original fields
even if all Q96 additions are absent. Ignore extra response fields and
omit new request options when talking to older agents. Do not depend on
a new capabilities field to update releases that predate it.

1. Check the assigned target and compare its reported release to the pin.
   If it matches, skip the update. A version string identifies a release
   only if builds use distinct release identifiers. The default
   [development version](../internal/buildinfo/buildinfo.go) is shared.
2. For a supported mismatch in either direction, supply the pinned
   binary with its checksum and request the switch when idle. Keep new
   work off that target until the transition completes. A busy reply means
   no switch was queued. Reconcile outstanding work before trying again.
   A reverted pin needs no per-target approval or separate downgrade request.
3. If the connection drops, reconnect within the controller's recovery
   budget. Check the running version and update outcome before deciding
   what happened. The original version can mean handover in progress, fallback or
   a request that never arrived. Do not blindly resubmit the switch.
4. Proceed only on the confirmed pin. Report fallback or an unresolved
   update separately from test failure. If the installed agent predates
   the required update calls or cannot authenticate, use a supported
   intermediate upgrade or external provisioning where available.

**Reverting a rollout.** Suppose release B starts successfully but breaks
a test that worked on A. Revert the controller pin to A and retain its
binary and checksum. Targets still on A need no change. Targets on B
switch to A and reconnect. If A fails its self-check or the switch falls
back to B, report the failed rollback and keep tests off that target.
If B cannot serve the update API, recovery needs an independent path.
During rollout the scheduler should give each target one authoritative
pin to avoid controllers switching it back and forth.

A release check cannot solve a broken local handover. The [systemd
experiment](experiments/2026-12-systemd-unit.md) found that the proposed
handover failed under the tested simple service. M8 still needs the
prototype for Q34 and Q66, including exclusive state ownership and fallback.

**Release checks (Q98).** Before adopting B, exercise A to B
to A with the actual previous pin, even if releases were skipped. Run a
tracked command on B, retain its result and request ID, switch back to A,
restart and verify that lookup and an identical repeat return the recorded
result without another execution. Check compatibility of configuration,
records and follow cursors as well as the HTTP calls. Cover an already matching
pin, a lost switch response, a failed self-check, fallback and a
restart after success. Verify that no test workspace is changed before the
pin is confirmed. Keep these checks separate from same-version OpenAPI
validation. Do not infer optional support from a 400 or silently drop
requested behavior. Revisit feature discovery only if tests must routinely
run on different feature sets without first updating.

## Compatibility checks before implementation

- **Path semantics.** Clarify in the [HTTP reference](../api/openapi.yaml)
  that listing and archiving open the requested directory through links,
  whereas entries within the tree are reported as links. Verify a linked
  root separately from a nested link. See [directory lookup](../internal/files/info.go).
- **Archive completeness.** [Archive traversal](../internal/files/archive.go)
  skips entries that disappear before they can be opened. Narrow the
  description of a complete archive to a stable source. Test a disappearing
  entry and a persistent unreadable one separately.
- **File mode.** [The server](../internal/server/files.go) accepts explicit
  `0000`. [Go WriteFile](../client/files.go) omits zero. Test omission,
  explicit zero and executable bits on Unix when specifying client parity.
  Changing zero's meaning in Go would affect callers using default options.
- **Scope.** The [M7 compatibility step](plan.md) concerns stored records,
  requests and cursors. It does not require settling every client convenience
  before Windows testing. Keep any new operation tied to an agreed requirement.
