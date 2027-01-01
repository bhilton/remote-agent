# Workload reference implementation

[Prepare and run the reference workload](../examples/workload/reference/README.md)
from a pinned manifest. [ADR 0057](adr/0057-workload-reference.md)
records the tradeoffs. See the
[framework trials](experiments/2026-12-workload-framework.md) for
qualification results. The [artifact example](../examples/workload/README.md)
remains independently runnable. No example is a release artifact.

A reader should be able to deploy the Go binary to a fresh target,
prepare a Python workload, run it without network access and explain
why it was safe or unsafe to start another operation.

## Who stops what?

| Owner | Responsibility | Evidence before continuing |
| --- | --- | --- |
| Framework | Assign a fresh workspace and bound both commands, observation and cleanup within one attempt | Same assignment, matching command outcome and phase evidence, cleanup reconciled |
| Agent runner or standalone outer owner | Keep installers and workload descendants inside the command boundary even if the Go binary dies | Outer cleanup disposition independent of test success |
| `workload prepare` | Obtain a trusted workload, install its declared dependencies and verify the runtime | Ready record published last after all installer children have drained |
| `workload run` | Check readiness and start the plugin with the prepared interpreter | Plugin result and cleanup of the plugin tree |
| SDK and `workload exec` | Start one argv without a shell, enforce its time limit and report the tool result | Matching operation result and verified tree drain |

Use a trusted workspace and trusted code. Process containment covers
descendants within the boundary. It cannot recover work handed to an
external service or prove a GPU or driver is healthy. Keep agent
credentials with the framework.

## Q101.1 — Prepare a fresh workspace

The framework supplies a manifest URL and an expected SHA-256 digest
from its trusted workload selection. Pass both as arguments alongside
an absolute path for a fresh workspace. Verify the exact downloaded
bytes before interpreting `workload.yaml`. Never fetch the expected
digest from the same response.

Use a small, versioned manifest with one Python project, its entry point
and a list of artifacts for the selected OS and architecture. Pin each
artifact by relative URL, byte length and SHA-256. Download uv, Python,
the plugin project and its locked wheel set during prepare. Neither uv
nor the project is embedded in Go. Keep the environment private to
the attempt. Limit the example to one trusted source and bounded downloads.
Exclude arbitrary install hooks, shared environment mutation, resume
and cache management.

Require HTTPS outside loopback tests. Reject credentials
in URLs, redirects and off-origin inputs. Check size and digest before
using each artifact. Bound extracted bytes and file counts and reject
paths or links that escape the workspace. Let uv handle Python project
dependencies from a verified local wheel set. Disable network access,
source builds and lock changes during installation. The project lock
travels with the downloaded workload. Keep the root uv lock for repository
development and tests. No second repository lock is needed.

Create the attempt directory exclusively. Build the environment at its
final path because installed scripts can embed absolute paths. Verify
the project and synchronize its locked dependencies during prepare.
Run a local interpreter check that imports the SDK and a declared
dependency. Persist attempt identity, manifest digest and relative
interpreter and entry paths in one ready record. Publish it atomically
after successful verification and installer cleanup. A failed attempt
can leave files. Never reuse that directory. A ready record alone cannot
settle a lost command response.

### Acceptance

1. Start with only the compiled workload executable, a writable parent
   and access to a controlled fixture origin. Use a fresh home and empty
   caches. Hide host uv and Python from discovery. Record actual requests
   for the selected runtime and workload inputs. Change the plugin input
   and demonstrate selection without rebuilding Go.
2. Stop the origin and deny external network access. From a new process
   and a different working directory, use the recorded interpreter to
   import the SDK and dependency and verify the expected plugin identity.
   No checkout, activated environment or inherited file handle is needed.
3. Reject a wrong manifest digest before parsing or requesting any
   artifacts. Reject a malformed or unsupported manifest,
   unsupported target, escaping path, corrupt or oversized dependency
   and truncated response. No unverified program executes. No failure
   publishes readiness or launches the plugin.
4. Interrupt a real transfer and an installer with a live child. Exercise
   a deadline, installer failure and a failed final publication. Verify
   the installer tree is gone or report uncertainty and block reuse.
   Check descendants independently from an enclosing test service or job.
5. Race two preparations for one directory. Exactly one acquires it.
   The loser leaves the winner's files unchanged. Refuse a stale directory.
6. Serve a redirect, an off-origin URL, an escaping archive and a package
   requiring a source build. Verify rejection without contacting a second
   origin, writing outside the workspace or running a build hook.

Use deterministic local fixtures in ordinary tests. Qualify real pinned
runtime artifacts separately on disposable targets. A stub installer or
an existing interpreter does not satisfy the bare-target case.

### Preparation results

The [hosted run](https://github.com/bhilton/remote-agent/actions/runs/53067979470)
passed with uv 0.14.0 and CPython 3.14.10 on Ubuntu 24.04 x86-64 and ARM64
and on windows-2022 and windows-latest. Each binary prepared two distinct
projects. Both imported synthetic SDK and dependency wheels after the
origin stopped. Linux used a private network namespace with only loopback.
Windows tests cleared the search path and checked interpreter identity.
They did not independently block outbound traffic or qualify Windows 10.

Cancellation and a successful installer leaving a live child both failed
preparation as intended in the installer tests. Two details mattered.
Writing to an empty cgroup's kill file caused the first launch to die on
the Ubuntu ARM64 guest. Check write access without sending a kill. On
[both Windows images](https://github.com/bhilton/remote-agent/actions/runs/53062018912)
after forced termination the job had zero active members before the
child handle signaled. The test waits separately on that original handle.
The attempt still fails when the installer leaves a child.

## Q101.2 — Run and isolate operations

Run invokes the prepared interpreter directly. Missing or inconsistent
readiness, missing runtime or unsupported containment fails before plugin
code. Never install during run. Give the SDK the absolute path of the
same Go binary. Each SDK call invokes exec with an argument vector,
unique operation ID and finite limit. Inherit ordinary tool output for
diagnostics. Return one bounded result per operation in a separate file
so a tool's stdout cannot be mistaken for a verdict.

Place children at creation. On Linux use a subgroup for the plugin and
one per tool. Send TERM to the operation, then force remaining members
after bounded grace. Require empty membership and group removal. On
Windows assign each tool to a private nested job at creation, keep the
last job handle with its owner and verify zero active members after
termination. On both platforms wait for the direct child and check
descendants even after a natural exit. Bound drain separately and leave
time for outer cleanup.

Start the operation timer at successful launch. Preserve the triggering
reason, any known exit status, whether force was used and the cleanup
disposition independently. A tool exit code belongs to the tool. Exec
success means it supplied a complete, matching result with verified
cleanup. If exec fails, the SDK fails the attempt even if a file exists.
Missing, duplicate, malformed or mismatched evidence is fatal.
Bound the SDK wait independently of exec's timer. Allow for launch,
operation, escalation and drain within the remaining attempt budget.
If exec hangs or fails, stop admitting calls and fail the plugin without
waiting indefinitely for siblings. Run drains the entire attempt and
has its own deadline in case the plugin stalls.

| Observation | Sample policy after verified drain |
| --- | --- |
| Natural exit within a maximum runtime | Evaluate the tool exit status |
| Maximum runtime exceeded | Fail the operation even if the tool exits zero during shutdown |
| Requested duration reached | Expected stop, report any force separately |
| Exit before requested duration | Fail the duration check even on zero exit |
| Exit races expiry with insufficient evidence | Withhold a pass |

### Acceptance

- Reject a missing or mismatched ready record, a missing interpreter
  and denied plugin placement. Assert that plugin code never starts.
- Run a duration-limited tool A alongside B. Both spawn children. Include
  a new-session child on Linux. An independent observer checks actual
  placement and holds stable process references before expiry. Require A
  and its descendants gone, fresh replies from B and its child and no
  stop signals at B before the plugin starts C. Repeat with resistant
  children and a Linux fork on TERM. For early zero exit and unexpected
  timeout, verify the sample fails and skips C even after verified drain.
- The plugin makes its own continuation decision. The test observes it
  without supplying an external permission signal. Record ordering at
  the decision point. Check arguments containing spaces and tool output
  that looks like a valid result. Verify distinct concurrent results.
- Deny tool placement, kill or hang exec while B is active, corrupt the
  result and simulate failed drain. Leave B blocked in the hung exec test.
  In each case verify no C, a failed attempt and cleanup of B by run or
  the outer owner. Kill the plugin and then, in a separate trial, kill
  run. Observe descendants independently of reported status. A missing
  cleanup observation must prevent a pass.

### Operation results

The [qualification workflow](https://github.com/bhilton/remote-agent/actions/runs/53071437993)
builds the SDK and tool wheels on the publisher. It checks the unmodified
plugin on each target after the origin stops. A separate
[observer](https://github.com/bhilton/remote-agent/blob/6de46ea4d7cdf5bb363ab0f3cf5bc7eb9faaadcd/observe.py)
instruments the submitted plugin to expose supervisor identities and
inject failures. The observer never grants permission to start C.

| Case | Required observation |
| --- | --- |
| Duration and resistant child | At continuation the pinned A processes have exited. B and its child have answered the new challenge without a stop marker. |
| Exit zero before duration, unexpected timeout or corrupted result | Run fails and C has no directory. |
| Kill exec A or the plugin | Run fails, B drains and C never starts. |
| Kill run | The attempt fails. On Linux the outer observer kills the preselected plugin cgroup. Windows relies on job handle closure. |
| Linux fork during TERM | The late child belongs to A and is gone by continuation. |
| Linux suspend exec A | The SDK bounds its wait. The plugin fails and run drains the stalled supervisor and both trees. |

Linux trials checked membership through the process cgroup and exit
through pidfds under a delegated service with only loopback networking.
Windows trials checked job membership and waited on original process
handles. The membership check alone cannot identify which nested job
owns a process. Targeted termination and independent sibling replies
test the effect of that separation. Native tests also inject accounting
failure and check that a placement or drain error cannot publish success.
These runs do not qualify Windows 10 or a Kubernetes deployment.

## Q101.3 — Qualify the framework path

Exercise the same sample locally under an outer owner and through the
installed Python client against a real agent (PROC-2, PROC-5, PROC-6,
PROC-11, LOG-2, FILE-1, QA-1). Use a delegated service with bounded
lifetime on Linux and an enclosing job on Windows for standalone tests.
Reject missing Linux delegation before starting work. No process-group
fallback qualifies. Keep the original example's fixtures and checks.

- Give each phase its own request ID and local deadline. Bind submission
  to the inspected instance. Lose each submission reply, reconnect and
  reconcile the original request. Never create a replacement attempt
  while a delayed submission could still run on the same assignment.
- Require ordinary zero exit, matching ready evidence and safe disposition
  before submitting run. Reject a stop, timeout or interruption even
  with a ready file. Kill prepare after publication and verify run is
  withheld. On Linux require cgroup cleanup `confirmed`, rereading
  the same process within budget when necessary. On Windows the agent
  [omits cleanup](../api/openapi.yaml). Require positive executor drain
  evidence on success. After owner loss require independent verification
  or withdraw the assignment. Never infer drain from an absent field.
- Stop the outer command while both tools are active. Check all pinned
  processes for exit. Lose the controller and verify the remote deadline
  still limits work. Leave resubmission and node recovery to the scheduler.
- Report command outcome, test verdict, evidence completeness and cleanup
  separately. A pass requires all four. Collect bounded results even on
  failure when possible. Preserve the original failure during reconciliation.

Run on Ubuntu x86-64 and ARM64 and both hosted Windows images. Track
Windows 10 qualification separately. Use macOS for portable logic and
refusal tests. Keep fault injection outside the sample and exercise
the real binary. The [probe results](experiments/2026-12-nested-timeouts.md)
establish feasibility only.

### Framework admission and recovery

Call `prepared.run_prepared` once per assignment with a trusted binary,
target OS and architecture, version, boot mode, manifest URL and digest.
Use a fresh attempt directory. Bound setup, each submission and wait,
reconciliation and evidence reads separately so their sum bounds the
attempt. Only the calling thread can authorize the next phase. Recheck
the inspected instance and readiness before run.

On a lost reply, page through retained history for the original request
ID and observe a unique match. Fail closed on ambiguity, absence or an
expired budget. A late POST can still arrive. Withdraw the assignment
if either command's cleanup is unknown. Even confirmed cleanup does
not authorize replay. The scheduler owns any new assignment.

Compare ready.json to the canonical sample record. Check the three
operation records and the fresh challenge and replies from both members
of B. Verify that neither recorded a stop through completion. Retain
partial evidence on failure. An early exit of A fails the duration test
even when C never starts and the evidence is incomplete. Windows executor success
signifies successful drain by construction. Require matching phase
evidence as well before reporting verified completion on Windows.

For recovery, check the original request ID, argv and timeout. Preserve
the first outcome in `phase.process` and reject any observed stop.
Keep the first stop from that snapshot or a timely matching cleanup
read in `phase.observed_stop`. A later reply without a stop cannot
authorize run. Coordinate local cancellation with phase admission
because a pending stop can publish after the final read.

Exercise the publication boundary by
killing a test command held open after real prepare returns. Exercise
controller death with a remote deadline shorter than the tool duration.
