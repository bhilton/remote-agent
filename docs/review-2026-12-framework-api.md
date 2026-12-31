# Framework API evaluation

On 2026-12-18 the review tested revision `8c5b2c8` on macOS ARM64 in
developer mode over loopback. Could a framework stage a suite, run a
test, recover its evidence and retire the workspace using HTTP alone?

The trial completed that sequence in a fresh directory per attempt.
Reusing a provisioned path raised a separate problem. Old inputs can
change which cases run, and stale results can make a failed launch look
successful. Recreating the directory can change who has access.

The observations below apply to the reviewed build. For current behavior
see the [Python client](../python/README.md), [HTTP contract](../api/openapi.yaml)
and [implementation and qualification status](plan.md#framework-api-changes-before-windows-10).

## Workspace preparation

The manual exercise used a temporary state directory and a separate
scratch tree.

| Exercise | Observed result |
| --- | --- |
| Repeat mkdir on an existing directory, then try ordinary deletion | A hidden file and nested directory survived mkdir. Delete returned 409. |
| Delete the listed children, then compare with removing and recreating the parent | The parent retained mode `0700` after child removal. Recreation produced `0755` on this machine. |
| Upload a script with explicit execute bits and run it in the chosen directory | The digest matched, the result appeared in the tar and repeating the same start returned the same process ID. |
| Call mkdir, list and recursively delete a directory link | Mkdir returned 200. Listing exposed the target's entries. Deleting the link left the target intact. |

Listing through a linked root and then deleting those entries could
empty another workspace. Checking the parent first cannot prevent a
concurrent substitution. The controller needs exclusive access under a
trusted, stable parent throughout cleanup and staging. A lost creation
reply followed by a conflict cannot establish who owns a directory.

[ADR 0032](adr/0032-file-access.md) records the workspace decision
(Q89–Q90). Exclusive creation shipped in M7.18. In-place cleanup remains
on hold pending [traversal checks](experiments/2026-12-directory-traversal.md).
A missing directory can itself indicate failed provisioning when a test
requires preconfigured permissions. That would be a reason to reconsider
an existing-directory-only operation.

## Framework trial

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

The helper produced a marker and the dump was synthetic. These results
do not establish application health, real dump performance or transfer
cost over a remote connection. The [portable Go workflow](experiments/2026-12-framework-workflow.md)
and [installed-wheel checks](plan.md#supported-python-client) are separate
evidence.

## Compatibility trial

The review also sent each proposed extension separately to `8c5b2c8`
over the same developer-mode loopback setup. The scratch file retained
its original bytes.

| Extension | Observed response |
| --- | --- |
| Q90 mkdir with `clean` or `exclusive` | 400 `invalid_request` for each |
| Q91 PUT with `create_parents` | 400 `invalid_request` |
| Q94 follow with `once=true&start=end` | 400 `invalid_request` |
| Q95 archive with `include` or `exclude` | 400 `invalid_request` for each |
| Q96 inspection | Agent info returned its seven existing fields. The space route returned 404 `not_found`. |

A 400 response alone cannot identify a missing capability. Even an
explicit false value for an unknown query parameter can break an older
agent's request. Silently dropping a requested option can change its
meaning. The framework checks the exact controller pin before preparing
the workspace. [ADR 0054](adr/0054-python-client.md#version-checks-and-recovery)
defines cross-version recovery. Release switching is [planned for M8](plan.md#m8-self-update).
Revisit feature discovery if tests routinely need to run against
different feature sets without first aligning versions.

## Conclusions and limitations

- **Staging (Q91–Q92).** A private attempt directory and waiting for the
  entire manifest before launch suffice only while the framework controls
  readers. A service watching a fixed path could see partial staging.
  Matching bytes cannot establish the required permissions. A prior
  stat cannot prevent a competing overwrite. Keep cleanup separate from
  retries because publication can precede a failed reply.
- **Bulk transfer.** The [staging experiment](experiments/2026-12-framework-staging.md#results)
  compared individual uploads with tracked extraction. For 1,000 small
  files without added delay, median times were 5.71 seconds with four
  connections and 0.166 seconds with a trusted tar and system extractor.
  Durability differed. The experiment measured no native ingestion API.
  Reconsider one if real staging exceeds its budget without a suitable
  extractor, or a client helper if callers duplicate traversal logic.
- **Readiness (Q93–Q94).** The trial drained existing history before
  launch. A full drain of a 1 GiB log transfers 1 GiB plus framing.
  The [end cursor](adr/0033-following-files.md) avoids that transfer,
  but a delayed line from a previous attempt can still match. Use an
  attempt-specific signal and check for early exit alongside a bounded
  readiness probe. A response from another instance cannot establish
  readiness. A marker can race a helper's exit. Even exit zero
  can mean setup failed if the helper must stay alive. A launcher that
  hands work off can legitimately exit. When matching lines, join
  fragments only within one stream and never across truncation.
  An interrupted group without a committed cursor cannot authorize launch.
- **Collection (Q95).** For a log tree and 30 known files elsewhere under
  one root, a tar plus 30 GETs takes 31 requests. A filtered archive
  takes one. This comparison counts requests only. Fetch large
  dumps separately for resume. A required artifact can be missing after
  a successful exit. Keep the outcome and collection status separate.
- **Recovery (Q96–Q98).** A boot ID alone cannot establish target
  assignment. For a lost start reply, the [replay contract](adr/0053-serving-instance-identity.md)
  requires the original request, request ID and inspected instance ID on
  the intended target while it retains the record. A failed search leaves
  execution uncertain. For the planned update flow, a lost reply requires
  reconciliation before any retry. The old version could mean a pending
  handover, fallback or a request that never arrived. During rollout,
  competing pins could cause repeated switches. If the serving agent
  cannot provide the update API, recovery needs an independent path.

### Limits of the evidence

The review raised three compatibility checks worth distinguishing from
the manual results.

- **Links.** The trial listed through a linked root. The [listing
  description](../api/openapi.yaml) discusses links inside a directory
  without distinguishing the root. Compare those cases separately before
  clarifying the contract.
- **Archives.** A disappearing entry can be absent from a tar. An
  unreadable selected entry can interrupt it. The [archive tests](../acceptance/archive_test.go)
  exercise persistent read failures. That leaves disappearance during
  traversal to check independently.
- **Unix modes.** [Go](../client/files.go) omits a zero mode.
  [Python](../python/tests/test_write.py) can send explicit `0000`, which
  the [HTTP handler](../internal/server/files_test.go) applies. The
  serialization and handler tests establish those behaviors separately.
