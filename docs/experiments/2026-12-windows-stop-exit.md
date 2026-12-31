# A missing parent exit code during a Windows tree stop

2026-12-28. PROC-5 and [ADR 0014](../adr/0014-stopping-a-process.md).

[Push CI on c71b355](https://github.com/bhilton/remote-agent/actions/runs/52391475988/job/162056852618)
reported a missing exit code in `TestStopReachesWhatTheCommandStarted`
under the Windows race detector. The same commit passed on retry. The
original log contains no parent exit timestamp or Windows exit status.

## What the test assumed at `c71b355`

The parent installs a console interrupt handler and starts a child.
The child installs its handler before signalling readiness. On interrupt
both write a temporary file and rename it. The child keeps running.
The parent calls `os.Exit(21)` after the rename. The test checks the
child's marker, the forced stop, the child's disappearance and the
parent's exit code. It never reads the parent's marker.

The child keeps the job alive for the entire one-second grace period.
The [runner](https://github.com/bhilton/remote-agent/blob/c71b355789d085456ff1ede474e4319c2f22f874/internal/runner/supervise.go#L118-L139) retains the parent code
only if it receives the wait result before the timer wins. It then
terminates the remaining job members. A later wait result alone cannot
establish whether the parent was killed.

## Distinguishing the two paths

The temporary probes ran independent copies of the race-enabled runner
test binary on `windows-latest`. A separate process handle allowed a
zero-time wait immediately after the grace wait. After collecting the
command, the probe read its Windows exit time and code from Go's process
state. The probe also timed signal receipt, marker publication, the
return from `cmd.Wait` and the call to terminate the job.

[Two controls at d1333cd](https://github.com/bhilton/remote-agent/actions/runs/52394168269)
produced the same missing-code assertion. Delaying the parent for 1.5 s
before exit left it alive at expiry and Windows reported forced exit 1.
Delaying delivery for 1.5 s after `cmd.Wait` returned left an already
exited parent with code 21. The latter demonstrates a separate limit
of using wait delivery as the observation point. Neither control
identifies the cause of the original failure.

Without injected delays, all 100 unchanged and 284 instrumented trials
in that run passed. At 20 workers the elapsed time from interrupt
receipt to the end of the parent marker operation reached 657 ms.

[Under heavier load at 4d4e692](https://github.com/bhilton/remote-agent/actions/runs/52394677284),
two of 384 instrumented trials at 32 workers failed. The parents handled
the interrupt within 9 and 13 ms of dispatch. Both markers existed in
each trial. Both parent handles were still unsignalled at expiry and
both Windows exit codes were 1. One parent spent 899 ms in the marker
step. The other left no post-marker diagnostic. The diagnostic itself
writes to stderr before exit, so this run cannot isolate marker cost.

## Removing the diagnostic write

[At 32 workers on 12c53b7](https://github.com/bhilton/remote-agent/actions/runs/52395257063)
all 1,920 trials passed. The probe kept the child's marker throughout.
With both markers the median interval from grace start to observing the
parent's wait result was 151 ms across 384 trials. Skipping the parent's
marker reduced that median to 8 ms in each of two 384-trial groups.
The remaining 768 trials used the unchanged binary.

[At 48 workers on 8bf6cda](https://github.com/bhilton/remote-agent/actions/runs/52395936467)
the unchanged test failed six times in 384 trials. Five reported the
missing exit code and one reported a missing child marker. All 384
probes skipping the parent marker passed. The next group, with both
markers, returned 376 of 384 results before the workflow's count check
failed. The log includes a runtime memory allocation failure. This
load exposes possible orderings but cannot estimate their frequency in
ordinary CI. The groups ran sequentially with different system load.

Of 27 missing codes in that last group, two had no wait result within
the collection limit. The other 25 had the following observations.

| Parents | At the grace check | Windows exit code | Ordering |
| ---: | --- | ---: | --- |
| 19 | Still running | 1 | Forced exit |
| 5 | Still running | 21 | Exited after the timer and before job termination |
| 1 | Already exited | 21 | Exited 2 ms before the timer, with wait returning in the timer's millisecond |

In all six cases with code 21, `cmd.Wait` returned 99 to 295 ms before
the call to `TerminateJobObject`. In one example, relative to grace start,
the timer won at 1,000 ms, Windows recorded exit at 1,314 ms, wait
returned at 1,316 ms and the runner called termination at 1,584 ms.

At `c71b355` the test assumed the parent could complete its file
operation and exit within a second. Heavy load could invalidate that
assumption. Separately, the runner decided whether to retain the code
before appending the escalation event to the journal. It discarded
results that arrived during the append, even when only the child was
subsequently killed. This conflicted
with the [API description of exit_code](https://github.com/bhilton/remote-agent/blob/c71b355789d085456ff1ede474e4319c2f22f874/api/openapi.yaml#L1527).
The original CI log cannot distinguish these paths.

## Verification and CI cost

Under [ADR 0014](../adr/0014-stopping-a-process.md#decision), the
[runner](../../internal/runner/supervise.go) rechecks for a wait result
after recording escalation and before requesting force. On Windows a
signalled command handle also proves earlier exit.
[TestStopWithDelayedWindowsWait](../../internal/runner/platform_windows_test.go)
checks that this preserves a voluntary exit of 1 even with delayed delivery.
Without evidence of earlier exit, 1 is indistinguishable from the job
termination code and the runner omits it. A late 21 remains attributable
to the command. [TestStopExitAtForce and TestStopKeepsLateVoluntaryExit](../../internal/runner/stop_exit_test.go)
cover these cases.

[Hosted comparison at a1998d4](https://github.com/bhilton/remote-agent/actions/runs/52399386523)
built the runner tests from `c71b355` and `f12da8d` on the same host for
each image. The revised mixed tree test skips the parent's marker and
allows three seconds for graceful exit. The child still has to publish
its marker and be forcibly stopped. All 192 race-enabled stress trials
per image passed with 16 workers running 12 trials each. This bounds the
load below the earlier memory exhaustion case.

Each entry below is the mean of three serial trials in seconds. The
last column sums the means of the three new regression tests, including
the delayed Windows wait with a voluntary exit of 1.

| Image | Build | Original tree test | Revised tree test | New regressions |
| --- | --- | ---: | ---: | ---: |
| windows-latest | Ordinary | 1.32 | 3.33 | 0.16 |
| windows-latest | Race | 1.33 | 3.33 | 0.20 |
| windows-2022 | Ordinary | 1.38 | 3.34 | 0.24 |
| windows-2022 | Race | 1.34 | 3.36 | 0.30 |

Across both builds the affected tests added about 4.4 seconds on
windows-latest and 4.5 seconds on windows-2022. Other packages run in
parallel, so these figures measure runner test time only. The stress
workflow is separate from regular CI.
