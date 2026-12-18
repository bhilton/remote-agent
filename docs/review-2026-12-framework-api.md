# Using the agent from a test framework

Reviewed revision `8c5b2c8` on 2026-12-18 against the [HTTP contract](../api/openapi.yaml)
and [requirements](design.md). These are proposals for evaluation. No new
requirement or endpoint is assumed.

The [review tracker](framework-api-review.md) records progress and open decisions.

**Start with one directory per test attempt.** Under a trusted parent assigned
by the framework, the current API can stage a suite, run it, collect evidence
and remove the tree. FILE-5 also requires support for a fixed path
whose permissions must survive cleanup. A retry at the same path can destroy the only
evidence from the first attempt.

## What “clean” needs to mean

Consider a suite that reads every file under `input` and writes `results.xml`.
Uploading today's inputs over yesterday's leaves removed cases in the suite.
If the executable fails to start, yesterday's XML could even pass today's run.
The framework should choose an explicit directory policy before staging.

| Intent | Available operations | What the caller must account for |
| --- | --- | --- |
| Ensure a directory exists | `POST /v1/files/mkdir` creates missing parents too. | 200 preserves all content. 201 reports creation. A regular file in place of the directory is a conflict. |
| Start fresh | Assign a unique attempt name and call mkdir. Stop on an unexpected existing directory. | A lost reply can leave an unclaimed directory. Choose another name or reconcile from the assignment record before reuse. |
| Replace a disposable directory | `DELETE /v1/files?recursive=true` with the path, then mkdir. | The path disappears between calls. The new directory can have different permissions, ownership or ACLs. Delete also accepts regular files and links. |
| Empty a directory in place | Shallow `GET /v1/files/list`, then recursively delete each immediate child. Check the final list before staging. | Preserves the directory itself. Costs one delete per child. Partial failure or concurrent writes can leave old inputs. |
| Remove after collection | Delete with recursion explicitly enabled for a tree. Treat `file_not_found` as success only when absence is the goal and the target and path are known. | Ordinary delete rejects a nonempty directory. Keep failures such as `file_in_use` visible. Retrying after reassignment can erase new work. |

**Creation does not reserve a name.** [MakeDirectory](../internal/files/content.go)
checks existence before calling `MkdirAll`. Two callers can both observe
absence and both succeed. Use the framework's assignment mechanism to
exclude other writers. If independent clients must claim the same path,
an exclusive create would need a defined way to resolve a lost success
reply. A conflict alone would leave the winner unknown.

**A directory path can be a link.** [Stat and listing](../internal/files/info.go)
follow the path used to open the directory. A listing reports links *inside*
it as links. Listing a linked workspace and deleting its children can
therefore empty another directory. Deleting the link itself removes only the
link. Restrict cleanup to assigned descendants of a trusted, stable parent.
Reject unexpected files and links when a directory is required. Inspect the
entry in its parent where necessary. That check cannot protect against a
concurrent substitution. The agent's filesystem root check does not protect
a sibling run or a shared parent.

The controller excludes other writers during preparation. The
[Q90 decision](framework-api-review.md#directory-decision-q90)
defines clean as creating a missing directory or emptying it in place.
It cannot promise rollback or make a delayed retry safe.

## Walk one attempt through the API

1. **Select the target.** Read `GET /v1/agent` for OS, architecture and boot
   information. Keep the target assignment and writable parent in framework
   configuration. A boot ID can be empty and does not identify the assigned
   machine (Q79). Build absolute paths using the target's rules. Use a
   tracked command for any required disk space or tool check.
2. **Stage inputs (FILE-1 to FILE-3).** Map a manifest of relative paths to
   the attempt directory. Reject absolute names, parent traversal and names
   that collide on the target before writing. Create leaf directories,
   including empty ones. PUT each regular file to `/v1/files/content` and
   compare the returned SHA-256 with the expected digest. Set `mode=0755`
   for a new Unix executable. The default is `0644` and Windows ignores mode.
   A lost reply can follow replacement. Repeat only identical bytes and
   options while still controlling the path. Start nothing until the whole
   manifest succeeds. Never restart cleanup as part of an upload retry.
3. **Run and recover (PROC-1 to PROC-6, PROC-9 to PROC-12, REL-4).** Persist
   the attempt path and a separate request ID for each command before
   submission. Use an absolute executable path, `argv`, `cwd`, labels,
   capture and a process timeout. A wait expiring leaves the command running.
   A successful HTTP start can still yield `start_failed`. Save the outcome
   before collecting output. After a disconnect, look up a known process ID.
   Repeat an ambiguous start only with the same request and ID while the
   intended target retains the record. An unsuccessful search cannot rule
   out execution (Q81).
4. **Check readiness and observe (LOG-1 to LOG-4).** Track a long-lived
   helper separately. Check for early exit while probing the service under
   a bounded deadline. A running process may still be initializing. Prefer
   an attempt-specific log or marker. A fresh `/v1/follow` reads old content
   too, so yesterday's “ready” can satisfy today's check. For a shared log,
   consume `once=true` before launch and resume from its last cursor. That
   costs a read of the history and cannot attribute other writers' lines.
5. **Collect and retire (FILE-2 to FILE-4).** Stop helpers and wait for
   writers to finish. Download a stable results tree with `/v1/files/archive`
   or list recursively and resume individual large files by offset. Check
   listing errors on each directory. A broken tar must restart. Neither
   method snapshots live data. Record missing artifacts separately from the
   process outcome. Retain the workspace on collection failure. Process
   record removal and workspace deletion are separate operations.

## Where to invest

| Priority | Gap | Next evidence or decision |
| --- | --- | --- |
| First | The Python example transfers one file at a time, requires parents and omits upload mode. The HTTP and Go APIs already cover those primitives. | Exercise the workflow above in a controller trial. Include directory operations, mode and structured failures in the supported Python client discussion (Q87). Keep retention, retries and cleanup policy in the framework. |
| Fixed paths (FILE-5) | No exclusive claim or operation to empty a directory while preserving its identity. | Implement the Q90 mkdir options and measure cleanup cost. Verify preservation of permissions under controller ownership. |
| Deferred (Q92) | Directory uploads are uncommon. | Use individual uploads. The [staging trial](experiments/2026-12-framework-staging.md) records the tradeoffs for larger sets. |
| Decided (Q94) | An initial follow transfers log history. | Implement the [one-shot end cursor](adr/0033-following-files.md) and verify appends between the baseline and resume. |

FILE-2 assumes small uploads. FILE-3 requires pulling trees. Neither calls
for resumable uploads or transactional publication of a suite. A private
directory and a launch barrier suffice when the framework controls the only
reader. A service watching a fixed path during staging would change that
conclusion. Fetching workload assets and copying or moving files on the
target are explicit [non-goals](design.md#2-non-goals).

## Evidence and next checks

A manual loopback exercise on macOS ARM64 used a temporary state directory
and a separate scratch tree in developer mode. Repeating mkdir preserved a
hidden file and nested directory. Ordinary delete returned 409. Deleting the
listed children preserved the parent's `0700` mode. Removing and recreating
it yielded `0755` on this machine. A script uploaded with explicit execute
bits matched its digest, ran in the chosen directory and produced a result
retrieved in the tar. Repeating the same start returned the same process ID.
Mkdir on a directory link returned 200, listing through it returned the
target's entries, and recursive delete of the link left the target intact.

### Framework trial

A temporary Python driver used HTTP directly against the same build on
macOS ARM64. The [tree acceptance cases](../acceptance/file_tree_test.go)
cover individual operations. This manual trial combined them across attempts.

| Exercise | Observed result |
| --- | --- |
| Start a helper that exits with code 7 against a log containing an old `ready` line | A fresh follow delivered `ready`. Resuming from the pre-launch cursor delivered no new bytes. A match without a baseline would have passed a failed setup. |
| Upload a configuration, then a fixture with a missing parent | The second PUT returned 404. The driver abandoned the attempt before launch, removed its tree and checked for absence. A sibling marker survived. |
| Stage a fresh attempt | Created an empty subdirectory, uploaded an executable, configuration, fixture and synthetic 4 MiB dump, and verified upload digests. |
| Start a helper and run the test | A helper wrote a readiness marker in its own attempt and waited. The driver read stdout while the test was still running. The test compared the inputs and exited 0. The helper reported `stopped` after stop and wait. A separate sleep with a one-second deadline reported `timed_out`. |
| Interrupt collection | The driver closed the dump response after 123,456 bytes, rechecked the recorded exit code and resumed at that offset. The combined bytes matched the original. The results tar contained the expected log and verdict. Cleanup left the attempt path absent. |

In a repeat run the driver discarded responses after receiving HTTP headers.
An identical fixture upload returned 200 and the expected digest. Repeating
the start with the same request ID returned 200 and the agent logged one
acceptance for that test. After deletion the driver checked absence with
stat instead of replaying delete. This exercises recovery after completed
operations. It leaves failures before headers and operations still in flight
untested.

**Recommendation after the trial.** Use a fresh attempt directory and
per-attempt logs wherever the workload permits. The trial needed no new
endpoint. Q90 covers the fixed-path workflow. Include
stale evidence and recovery in a repeatable framework test when building
the supported client.

### Remaining checks

On Windows, hold a child open without delete sharing, try a junction at
the workspace boundary and check inherited permissions after recreation.
Verify that incomplete cleanup blocks launch and unrelated data survives.
The local trial used a marker-producing helper and synthetic data. It
does not establish service health, real dump performance or deployment
cost over a remote connection.

See [ADR 0032](adr/0032-file-access.md) for file semantics,
[ADR 0033](adr/0033-following-files.md) for cursor limits and
[ADR 0021](adr/0021-repository-layout-and-client.md) for the
client boundary.
