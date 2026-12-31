# Workload supervision experiments

On 2026-12-31 we tested failure boundaries around the agent at `6adf1d1`.
These observations inform the [workload supervision review](../review-2026-12-workload-supervision.md).
They do not change the contract. The experiments used synthetic tools
and the repository example. They did not run the separate workload SDK,
real GPU workloads or a production scheduler.

## Reproduction

The disposable branch `experiment/nested-containment` holds the source.
Use a separate checkout at `089bdb09f9cc8d5e89589234e6953e271920b9a7`
for the probes. The workflow on that branch runs only on a push to that
branch. Do not merge the probe branch. The Windows patch is for a
throwaway Windows build. None of the probes require a change to a
deployed agent.

| Probe | Revision and environment |
| --- | --- |
| Windows primitives | `6e94e9e`, Actions run `53013617804`, Server 2022 and 2025 x86-64 |
| Pod admission and full disk | `e290dcd`, run `53013867820`, Ubuntu 24.04 x86-64 |
| Windows runner comparison, repeated disk and pod probes | `089bdb0`, run `53014245137`, same hosted images |
| Linux nested operations and client observations | Sources at `089bdb0`, Ubuntu 24.04.5 ARM64 guest, kernel `6.8.0-147-generic`, macOS ARM64 host |

The hosted jobs have read-only repository permissions. For local trials
use disposable state, enabled Python assertions and the checkout root.
Keep the independent observer outside the processes being terminated.

## Linux nested operations

Run `sh probes/linux/run.sh <guest>` from macOS with a running Ubuntu
ARM64 Lima guest. It builds the static agent and a Go fixture, then runs
an ordinary user's transient service with delegation and a lifetime limit.
Each run tests two cgroup failures and one process group control.

The agent tracked an executor and an unrelated command. The executor
started two operation supervisors. Each started a tool in a new process
group and the tool started a child in a new session. The cgroup trials
placed each tool directly into a distinct subgroup at creation. The
observer verified membership, opened pidfds before injecting failures
and requested fresh responses after each failure. Grace was zero.

In six repetitions of all three cases, killing supervisor A left its tool
and child responsive in **18 of 18** trials. In the 12 cgroup trials the
observer wrote to A's `cgroup.kill`, verified `populated 0` and checked
both exits. B and the executor still responded. This demonstrates that
a surviving supervisor *could* recover A. The kernel did not do so
automatically and the fixture relied on the observer for this step.

| Next failure | First finished snapshot | Independent observation |
| --- | --- | --- |
| Executor killed, cgroup | Exit 137, cleanup pending once in six trials | All six reached confirmed with B gone |
| Runner killed, cgroup | Interrupted with runner lost, pending in all six | All six reached confirmed with B gone |
| Executor killed, process group | Exit 137, no cleanup field | B's tool and child still responded in all six |

In the process group control, killing A's group also missed its
new-session child. The observer removed escaped processes. The unrelated
command answered a fresh challenge in every case. The observer checked
exit before service teardown. A further run of all three cases from the
archived sources reproduced the outcomes.

### Standalone launcher loss

On the same guest, five transient user services tested an optional
outer boundary without an agent. For each trial use a fresh working
directory and unit name. Start a service with
`systemd-run --user --collect --expand-environment=no`, an explicit
working directory, `Delegate=yes`, `RuntimeMaxSec=25` and
`TimeoutStopSec=1`. Run this shell body as the main process.

```sh
setsid /bin/sh -c 'trap "" TERM; echo $$ >child; exec sleep 20' &
echo $$ >owner
wait
```

The first setup attempt omitted `--expand-environment=no`. The manager
expanded `$$` to a single dollar sign and the observer rejected the PID.
The five measurements used literal shell input. The observer verified
the main PID against the unit, both cgroup memberships and the child's
new session. The service reported `ExitType=main` and
`KillMode=control-group`. From outside the service, the observer opened
both pidfds and sent SIGKILL only to the main process.

The child was still alive 250 ms after observing main process exit in
all five trials. Its pidfd signaled 1.078 to 1.213 seconds after the
kill request, well before the sleep ended. This tests service cleanup
of a synthetic standalone attempt. It gives no per-operation guarantee.
Launching a separate service from inside a tracked command could move
the work outside the agent's group. The [shipped agent unit](2026-12-systemd-unit.md)
has a different purpose because its running commands must survive
agent replacement.

## Finished before cleanup confirmation

In the delegated guest, run `probes/environment.py sample` with Python 3
from a fresh writable directory and `AGENT` set to the absolute agent
path. Use `systemd-run --user --pipe --wait --collect -p Delegate=yes`
with an explicit working directory and agent environment variable.
The probe starts a loopback developer agent and runs 100 sequential
`/bin/true` commands. Of the first finished observations, 62 reported
`unconfirmed`. All 62 reached `confirmed` on read-only lookups. The probe
reads immediately, then sleeps 10 ms between retries. The largest observed
delay was 12.24 ms. This does not establish a timeout bound.

We also exercised the [remote example](../../examples/workload/remote.py)
over mutual TLS through a loopback SSH forward. The controller used
Python 3.15.3 and the installed wheel built from the checkout. The guest
ran the normal agent as an ordinary user under the same delegation.
Each series alternated ten final-only collections and ten with live
callbacks. The real Go executor wrote and verified 4 KiB per attempt.

| Series | Passed with complete evidence and exit zero | Initial cleanup pending and remote success false | Confirmed on first lookup after return |
| --- | --- | --- | --- |
| First | 20/20 | 12/20 | 20/20 |
| Repeat | 20/20 | 13/20 | 20/20 |

The [example explicitly requires confirmation](../../examples/workload/README.md#interpret-results).
The measured revision evaluated the first finished snapshot even when
evidence collection took longer. Preserve that observation. Recheck the same process on
the verified assignment before making a scheduling decision. A pending
marker alone gives no reason to repeat a successful operation. This
agrees with the [earlier timing study](2026-12-linux-cgroup-cleanup.md).

To reproduce, follow the [remote example setup](../../examples/workload/README.md#run-through-an-agent)
using a development build at this revision. Put the ARM64 executor
named `executor`, the test CA certificate `ca.crt`, `client.crt` and
`client.key` in a private temporary directory. Use the installed wheel's
interpreter with `PYTHONPATH=examples/workload` and run
`probes/attempts.py <directory> <https-loopback-url> <guest-workspace>`.
Use a fresh guest workspace and remove the temporary credentials afterward.

### Framework cleanup reconciliation

We repeated the HTTPS probe on the same ARM64 guest with the agent,
executor and installed wheel built from `2bbba36`. Only the example
framework changed between the baseline and the two follow-up series.
Each series alternated ten final-only attempts and ten with callbacks.
All 60 attempts exited zero with passing verdicts and complete evidence.
The independent lookup after return confirmed cleanup in every case.

| Framework | Initially unconfirmed, final-only | Initially unconfirmed, live | Remote success |
| --- | --- | --- | --- |
| Baseline | 7/10 | 9/10 | 4/20 |
| Bounded reads | 7/10 | 7/10 | 20/20 |
| Repeat | 10/10 | 8/10 | 20/20 |

For the follow-up series, run the same probe with the updated framework
on `PYTHONPATH`. After the independent lookup, assert
`result.success and result.cleanup == after.cleanup == "confirmed"`.
Count initial observations using `result.process.cleanup`. The 32
delayed confirmations show why both values matter. This probe exercises
ordinary release timing. Scripted tests cover blocked reads, identity
conflicts and replies outside the budget.

## A start still in flight

On macOS run `PYTHONPATH=examples/workload .venv/bin/python -B probes/delayed.py`
after setting up the workspace. A standard-library HTTP adapter passed one
start from the [example supervisor](../../examples/workload/supervision.py)
to a developer agent, withholding the final body byte. This controls
delivery timing without relying on a network fault or testing SDK TLS.

After a one-second deadline and 200 ms of reconciliation, the supervisor
returned at 1.201 s with no known process. The agent reported an empty
process list and positive cleanup readiness. The marker was absent.
Releasing the final byte produced HTTP 201, exit zero and a marker.
There was no retry or stop. The repeat gave the same result.

A separate, previously unsubmitted request bound to the old instance
returned 409 `agent_instance_changed` on a replacement agent with the
same state. No marker appeared. This control does not cancel accepted
work. It shows why an old attempt's ability to submit commands matters
even if no work is visible at one instant.

### Recovering a late start

We repeated the split-body probe on macOS at `211a2bc`. The supervisor
returned after 1.205 seconds. The list was empty and cleanup was ready.
The held request then executed once. A replacement refused the separate
unaccepted request with `agent_instance_changed`.

The [installed-wheel case](../workload-events.md#qualification-against-a-real-agent)
holds the call before HTTPS transmission so the test can use the public
client on every platform. Run it from the repository root with
`PYTHON_CLIENT_INTEGRATION=1 go test -count=1 -run '^TestPythonClient$/^workload$/^failures$' ./acceptance`.
To check coverage in an isolated copy, we discarded the returned request
ID whenever the process was unknown. The existing failure suite passed.
The delayed case rejected the missing ID before attempting recovery.
With the ID restored, stopping at the first page missed the late command
and failed the unique-match check.

## Windows job lifetime

At `6e94e9e` run `go test -v -count=5 ./probes/windows` on each Windows
image. All six cases passed five times on each image. A separate guard
job contained both operations for teardown. The observer held process
handles and checked membership and liveness before terminating the owner.

| Condition at owner death | Observation |
| --- | --- |
| Suspended, before job assignment | Still alive at 300 ms without running the child |
| Suspended, assigned at creation with kill on close | Process handle signaled |
| Running, ordinary job | Tool and child answered a fresh challenge |
| Running, kill on close after separate assignment | Both exited |
| Running, assigned at creation with kill on close | Both exited |
| Duplicate job handle deliberately retained | Both answered until the extra handle closed, then exited |

In every case the sibling still answered and drained on loss of its
own supervisor. The probe used `PROC_THREAD_ATTRIBUTE_JOB_LIST` for
placement at creation. It does not qualify Windows 10, desktop behavior,
script quoting, environment handling or inherited standard streams.

### Conditional close in the actual runner

At `089bdb0` the workflow copied `probes/loss_windows_test.go.txt`
into the acceptance harness. It ran the unchanged agent first, then
applied `probes/runner.patch` only on the disposable Windows hosts.
The patch enabled kill on last job handle close before assignment for
`stop` only. It kept the existing suspended creation sequence.

The test opened handles to a gated command and its child, verified both
were alive, killed the real runner and required `interrupted` with
`runner_lost`. It ran each combination three times per image.

| Policy | Baseline, both images | Conditional close, both images |
| --- | --- | --- |
| `stop` | Both wrote fresh markers after release in 6/6 | Both handles signaled before release in 6/6 |
| `keep` | Both wrote fresh markers after release in 6/6 | Both wrote fresh markers after release in 6/6 |

Selected existing checks for agent replacement, ordinary leftover
handling, stop and deadline also passed on the candidate. The full
suite was not run against the patch. For example,
[`TestProcessWhoseRunnerIsLostIsInterrupted`](../../acceptance/process_restart_test.go)
requires a survivor and ran only on the baseline. The interruption record
alone did not distinguish survival from death. A controller has no access to the
observer's handles. The test does not establish that drain preceded
the agent's response or cover a crash before assignment.

### Denied job accounting

At `9ad7994`, the runner could finish a stop while a child was still
running. [Run 53029984864](https://github.com/bhilton/remote-agent/actions/runs/53029984864)
exercised the client and timeout paths twice each on `windows-2022` and
`windows-latest`. In all eight cases the child survived until teardown
and the runner recorded no force. With the accounting change,
[run 53030255756](https://github.com/bhilton/remote-agent/actions/runs/53030255756)
passed all eight cases. Each recorded force, preserved exit code 21
and emptied the job before teardown.

To reproduce on Windows, run
`go test -v -count=2 -run '^TestStopWithDeniedJobAccounting$' ./internal/runner`.
To test the baseline, use the same tests with the runner implementation
from `9ad7994`. The command exits with code 21 and leaves one child.
The test supplies the exit to the stop path, suppresses console signals
on the shared test console and uses a duplicate job handle with
[termination rights only](https://learn.microsoft.com/en-us/windows/win32/procthread/job-object-security-and-access-rights).
It checks for access denial during setup and uses the original handle
to observe drain after force. The job uses `keep` so closing it cannot
mask a missed termination.

The experiment isolates a query failure. It does not measure how often
a normal runner encounters one or exercise the separate member listing
used to count leftovers on ordinary exit.

## Container admission

The hosted workflow loaded the agent and a Python observer into a local
kind cluster running Kubernetes v1.37.0. Two pods ran as UID 65534 with
service account token mounting disabled. Both agents failed to create
the startup probe directory on the read-only cgroup mount. Both reported
containment unavailable and refused a start with 503
`containment_unavailable`. A separately configured agent in each pod
started a counter under `process_group`. Neither agent fell back on its own.
In the repeat, both reads of the second pod's counter followed deletion
of the first pod. It advanced from 55 to 65 with unchanged pod UID and
restart count. The test checks continued execution in the sibling.
It does not prove that deletion always reclaims the first pod's resources.

This is an ordinary pod result. Writable delegation, production runtime
policy, node loss and concurrent GPU access remain unqualified.

## Full state during a client stop

The workflow ran a separate unprivileged container without networking
and selected `process_group`.
A 4 MiB tmpfs held state including a 512 KiB reserve. After observing
the running command, a gate allowed up to 8 MiB of writes to captured
stdout. The writer recorded its PID outside state when space ran out
and then slept. The observer checked a live pidfd and zero free blocks.

The client stop returned 500 `disk_full`. The agent logged a failed
write of the temporary stop request file.
The five-second runner deadline with zero grace still removed the writer.
The observer found zero free blocks after the pidfd signaled. Lookup returned 200,
`timed_out` and forced escalation both before and after freeing the
reserve. The probe does not establish that every full volume allows a
final record. See [full state recovery](2026-12-ubuntu-full-state.md)
for failure to record the outcome itself. The [cgroup trials](2026-12-cgroup-full-state.md)
separate that failure from blocked force and release after runner exit.
