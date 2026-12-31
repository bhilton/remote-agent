# Can one operation time out while another keeps running?

**Investigation only** (PROC-5, PROC-6, PROC-11). The agent supervises
one submitted command. The question here is whether a workload inside
that command can stop tool A, leave B alone and safely start C. These
fixtures use synthetic Go supervisors based on `e9ad364`. The actual
Go workload binary and Python SDK were unavailable for qualification.

**Yes, with two checks.** The stop must reach only the intended operation
and the supervisor must verify that the entire operation has drained.
On Linux a successful tool exit left a live child. On Windows a sibling
answered a fresh request despite receiving the other operation's break.
Checking just the exit code or sibling liveness would miss these failures.

## Prepare and run

The proposed deployment follows the framework's existing split.

1. Deploy the Go workload binary. Submit `workload prepare` to fetch the
   dependencies declared in `workload.yaml` and provision the uv project
   from `pyproject.toml` for a Python workload. Give preparation its own
   deadline. Include any bootstrap tools absent from the target in the
   preparation plan.
2. Require successful preparation and confirmed cleanup before using that
   workspace. On failure or ambiguous completion, keep the partial workspace
   out of use. Reconcile the original command before retrying.
3. Submit `workload run` as a fresh command against the same prepared files.
   Establish containment again. Start the prepared interpreter directly
   so dependency resolution cannot consume an operation's runtime budget.
   Use the same path for standalone runs under an appropriate outer owner.

Only files need to cross that handoff. The Linux probe copied a local
plugin, wrote a dependency-free project and ran uv 0.14.0 sync offline
with system Python 3.12.3. The plugin checked its virtual environment.
In all 45 remote trials the observer verified that prepare's command
cgroup had disappeared before submitting run, then checked run's distinct
command cgroup. Standalone invocations shared the delegated test service.
This exercises the process handoff. YAML interpretation, bootstrap,
downloads, interrupted installs and cache sharing remain untested.

## Linux results

Five rounds on Ubuntu 24.04 ARM64, kernel 6.8.0-147-generic, under an
ordinary account with cgroup v2 delegation. Each round ran eight cases
standalone and the same eight through the real loopback development
agent plus one remote stop. All 85 cases met the assertions.

```text
run                                  outside the attempt subgroup
  attempt                            Python plugin and Go exec A and B
    A                                tool A and its new-session child
    B                                tool B and its new-session child
    C                                later short operation
```

Go placed each tool into its subgroup at creation with `UseCgroupFD`.
An external observer checked actual membership and held pidfds before
arming A. The 350 ms timer started at that barrier to isolate stop
behavior from startup. It fired at 350–351 ms in 30 trials. A's supervisor
sent TERM to the subgroup's members, allowed 250 ms for drain, used
`cgroup.kill` if needed and waited for the direct tool. It required
`populated 0` and removed the group before reporting completion.

| Case | Trials | Observation |
| --- | ---: | --- |
| Duration, cooperative child | 10 | Tool exited 21 on TERM. No force needed. |
| Duration, resistant child | 10 | Same exit 21. Force required. |
| Duration, fork on TERM | 10 | Observer pinned a late child in A. Force drained A. |
| Early exit | 10 | Tool exited zero before expiry. Force still required for its child. |
| Kill exec A, recover | 10 | Both orphaned processes replied. The plugin requested cleanup from run, which held A open from before launch. C ran after selective drain. |
| Kill exec A, abort | 10 | Both orphans replied here too. Plugin failed and run drained the attempt including B. |
| Remove A before launch | 10 | Starting with the stale descriptor failed with ENOENT. No tool A marker or fallback. Attempt aborted. |
| Kill plugin | 10 | Run drained both operations and failed. |
| Agent stop with zero grace | 5 | Outer outcome was stopped with confirmed cleanup. |

In the 50 continuations the observer required A's group to be absent,
its pinned processes to have exited and B's tool and child to answer
fresh requests without TERM markers before allowing C. At C completion
it checked that exec B was alive. At the end of every trial all pinned
processes had exited and the attempt group was gone. Every remote run
reported confirmed cleanup. The fixture's continuation after early exit
tests isolation only. A duration test could still fail.

The plugin cooperated and the observer controlled admission to C. Run
did not independently detect exec loss or prevent a plugin from bypassing
the gate. Selective recovery used a known group held open in advance.
A production supervisor would need to establish ownership before launch
and handle concurrent admission, failed drain and stale requests. The
[ordinary pod experiments](2026-12-workload-supervision.md) give no basis
for assuming this delegation on Kubernetes.

## Windows results

[Both hosted images](https://github.com/bhilton/remote-agent/actions/runs/53056558007)
passed three repetitions each of four cases. The images were
`windows-2022` and `windows-latest` (then `windows-2025-vs2026`).
A private fixture console
kept broadcasts away from the CI host. A coordinator and two operation
owners ran under an outer job. Each owner placed its tool in a nested
job at creation. Each tool spawned a child. Each role installed a
handler to record any break it received and keep running.
Before broadcasting, the sender verified
the complete console membership.

| Console arrangement and action | Break observed in all six repetitions per case |
| --- | --- |
| Shared, A broadcasts | All seven roles including B and the coordinator |
| Private per owner, A broadcasts | A's owner, tool and child |
| Shared, terminate A's job directly | None |
| Private per owner, coordinator broadcasts | Coordinator alone |

Each case ended A's tool job with `TerminateJobObject`, checked zero
active members and waited on both process handles. B's three roles
and the coordinator then answered a fresh request. The guard job
drained at teardown. This measured broadcast reach and forced cleanup.
Graceful tool exit remains untested. The Go fixture ran without the agent or
Python. Windows 10, redirected production streams and real tools still
need qualification.

## Recommendation for review

Keep operation policy in the executor and SDK. Use distinct results for
a requested duration, an unexpected timeout and early exit. Report
escalation and cleanup separately. For a trusted plugin, start by
aborting the attempt on loss of exec or uncertain cleanup. Defer a
parent recovery protocol until continuing after owner loss is necessary.
The framework can reconcile the outer command before releasing resources.
No per-tool agent endpoint is needed for these cases.

On Windows, avoid a shared-console broadcast for an individual timeout.
Where forced termination is acceptable, target the operation job.
Where graceful stops matter, test a private console per owner and an
explicit way for run to forward outer cancellation. Reserve time for
the outer forced stop even if forwarding fails.

Next, run the same sibling and owner-loss checks with the actual SDK,
including cancellation during prepare and a plugin that catches an exec
failure and immediately starts C. That last case distinguishes a trusted
SDK convention from a gate enforced by run.

## Reproduction

Use disposable hosts. The [Linux fixture](https://github.com/bhilton/remote-agent/tree/fe7a7c31d1a87b0e3672d45aee0d2fac6039e5d7/probes/opslinux)
and [Windows fixture](https://github.com/bhilton/remote-agent/tree/0a56b6265ee83869560eb81c31b8f976c8f63070/probes/opswin)
are on the experiment branch only. From the Linux revision's checkout
root, as a non-root user with uv 0.14.0 installed, run the last command
five times. Leave Python assertions enabled.

```sh
p="$PWD/probes/opslinux"
CGO_ENABLED=0 go build -o "$p/agent" ./cmd/remote-agent
CGO_ENABLED=0 go build -o "$p/probe" ./probes/opslinux
cp "$(command -v uv)" "$p/uv"
systemd-run --user --quiet --pipe --wait --collect -p Delegate=yes \
  -p RuntimeMaxSec=90 -p TimeoutStopSec=2 -p KillMode=control-group \
  python3 -B "$p/observe.py"
```

Expect 17 result objects per round. On each Windows host use
`go test -count=3 -v -timeout=4m ./probes/opswin` at the Windows revision.
Expect twelve passing subtests and compare the recorded recipients.
