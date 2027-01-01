# Assigning the Windows job at process creation

2027-01-01 UTC · PROC-1, PROC-2, PROC-3, PROC-5, PROC-6, PROC-11, QA-1

**Creation-time assignment closed the observed gap for default
`stop` commands.** In each run all four suspended children exited on runner loss.
With `keep`, all four survived. The prototypes exposed executable lookup
hazards. The [runner checks](#runner-verification) exercise containment
and executable identity together.

## What changed in the probe

The [matched trial](2027-01-matched-phase.md#windows-before-job-assignment)
interrupted the runner between suspended creation and assignment. Four
suspended roots survived. [ADR 0014](../adr/0014-stopping-a-process.md) explains
why PROC-11 requires membership from creation.

The [scratch launcher][launcher] built the job first and passed
`PROC_THREAD_ATTRIBUTE_JOB_LIST` to `CreateProcess` alongside an explicit
standard stream handle list. The job handle stayed private. The runner
verified membership in that specific job, opened a Go process reference
and paused before resuming the returned primary thread. It no longer
needed to enumerate threads. Microsoft [documents the attribute][api]
for Windows 10 and Windows Server 2016 onwards.

The [observer][gate] pinned the runner and child, checked their relationship
and killed only the runner. It sampled the child handle one second after
settlement and runner exit, before killing any survivor. The enclosing
watchdog job stayed open. Membership in that enclosing job alone would
have told us nothing about the command's own job.

## Before the first instruction

The [first run][run] used both a batch script and a standalone executor
on each of `windows-2022` and `windows-latest`. Each row covers four
trials. The controls used the same job policy as the agent.

| Injection | Client result | Independent observation |
| --- | --- | --- |
| Kill runner before resume, default stop | `interrupted`, `runner_lost` | All four child handles signalled without help |
| Kill runner before resume, keep | Same interruption | All four remained alive at sampling and the observer killed them |
| Supply invalid job handle | `start_failed` | CreateProcess failed with an invalid-handle error |

No start time or PID was published. No tool or result marker appeared.
The sibling answered in every case. Cleanup readiness was true even
for the four survivors. The client could not distinguish the two physical
outcomes from interruption and readiness alone. Assignment establishes
membership. Closing the last job handle triggers termination only when
the runner has set kill-on-close.

On each image 16 phase trials repeated the matched Windows matrix and
added normal exit with `keep` for each launch form. The nested helper remained responsive
after its tool exited. Finish, client stop, phase death, HTTP replacement
followed by finish, runner death and remote timeout all cleared the
pinned processes under default policy. Without a remote deadline, loss
of the submitting controller left the phase running through the seven-second
control. On normal exit with `keep` the helper alone survived and answered.
The observer recorded survivors before teardown and checked sibling isolation.

## Launch compatibility

The first prototype passed 22 selected acceptance cases on each image,
including argument quoting, environment, capture, scripts, stopping,
deadlines and runner loss. The argument test passes an absolute helper
path. It cannot detect a change in relative executable lookup.

In a separate working directory the verified v0.1.61 agent launched
`.\phase.exe` and `.\phase`. The first prototype reported file not found for the
explicit name and access denied for the extensionless name on both images.
Both agents passed the absolute control. Passing `cmd.Path`
directly to Windows skips Go's executable resolution against `cmd.Dir`
and extension lookup.

The [second run][second] placed a separate copy of `phase.exe` in the
runner's working directory. The [fixture][fixture] compared the running
image by file identity and checked the original `argv[0]`. When the
requested file was missing it also placed `phase.exe.exe` in the requested
directory. Both images produced these results.

| Requested program | Shipped v0.1.61 | First prototype | Revised probe |
| --- | --- | --- | --- |
| Absolute path | Requested copy | Requested copy | Requested copy |
| `.\phase.exe` | Requested copy | Runner's copy | Requested copy |
| `.\phase` | Requested copy | Start failed | Requested copy |
| Missing `.\phase.exe` | Start failed | Runner's copy | Start failed |

The [revision][revision] joined ordinary relative paths containing a
directory to the absolute requested working directory and used
`exec.LookPath` there only for extensionless names. It left the argument
list intact. The revised probe reproduced the first run's containment
results across 12 gated starts and 32 phase trials. All 22 selected
acceptance cases passed again on each image. The [workflow][workflow]
archives the observations in `gate.json`, `rows.jsonl`, `paths.json` and
`acceptance.txt` alongside the tested revision.

## Executable lookup regression coverage

The [Windows acceptance test](../../acceptance/process_path_windows_test.go)
checks the loaded file by identity, the original `argv[0]` and the working
directory. Separate copies of the same program can print identical output
and exit successfully even when the launcher chose the wrong file.

The [first control](https://github.com/bhilton/remote-agent/actions/runs/53102244726)
ran the test against the initial prototype and the shipped launcher on
both hosted Windows images. The shipped launcher passed all eight cases
twice per image. The prototype failed five. It selected the runner's copy
for ordinary and same-drive relative names, launched a missing target's
namesake and failed to resolve extensionless names with either `.exe`
or `.com`. Absolute, rooted and inherited-directory controls passed.

The [second control](https://github.com/bhilton/remote-agent/actions/runs/53102387863)
repeated the comparison with the revised prototype. It passed seven
cases on each image. A same-drive relative name such as `C:probe.exe`
still ran the runner's copy even though the child reported the requested
working directory. The shipped launcher again passed every case. The drive-relative
case distinguishes the revised prototype from the runner implementation.

## Runner verification

The existing runner-loss case waited for a running child. It could not
see a stranded process before resume. In the [baseline run](https://github.com/bhilton/remote-agent/actions/runs/53104371662)
a test adapter exposed the suspended process immediately after
`Cmd.Start` and before assignment. It was outside the intended
job on both images. Closing the job left the default-policy child alive
through a ten-second wait. The test terminated it before returning.

The [runner test](../../internal/runner/assignment_windows_test.go)
checks the specific job immediately after creation, then closes its last
handle. An invalid job must fail creation. A separate
[resume failure test](../../internal/runner/launch_windows_test.go)
denies permission to resume the thread under `keep`. The runner must
terminate the child without running it. A pinned handle verifies exit.

The [implementation run](https://github.com/bhilton/remote-agent/actions/runs/53104714633)
repeated all 32 phase trials on the two hosted images. A separate test
build paused immediately after successful creation for eight runner kills.
In each launch form the suspended child exited under `stop` and survived
under `keep`. All sibling controls passed. The executable lookup suite
also checked a dotted base name and rejection of an implicit program
from the current directory. All ten lookup cases passed on both images.

## Limits

The phase and gated trials used an installed v0.1.61 Python wheel and
loopback mutual TLS. The acceptance controls used the Go client in
developer mode with temporary directories on drive letters. These hosted
trials do not measure crash frequency, interrupt the kernel during creation,
establish Windows 10 behavior or prove the absence of unobserved processes.

Executable identity checks assume stable files during launch. The
native launcher repeats extension lookup for absolute paths when Go's
cached selection is private. A caller needing a particular executable
should supply its full path including the extension.

A framework requiring automatic reclamation should use the default and
check independent evidence before reuse after an interrupted Windows
start. With `keep`, runner loss can leave even a suspended child alive.

[api]: https://learn.microsoft.com/en-us/windows/win32/api/processthreadsapi/nf-processthreadsapi-updateprocthreadattribute
[launcher]: https://github.com/bhilton/remote-agent/blob/836286757681349b767762b0b31db3235ed3107a/internal/runner/atomic_windows.go
[gate]: https://github.com/bhilton/remote-agent/blob/836286757681349b767762b0b31db3235ed3107a/gate.py
[run]: https://github.com/bhilton/remote-agent/actions/runs/53099439702

[second]: https://github.com/bhilton/remote-agent/actions/runs/53099812326
[fixture]: https://github.com/bhilton/remote-agent/blob/95d07c2173991ec6337ce9eb649f67a81d46feba/matched.py
[revision]: https://github.com/bhilton/remote-agent/blob/95d07c2173991ec6337ce9eb649f67a81d46feba/internal/runner/atomic_windows.go
[workflow]: https://github.com/bhilton/remote-agent/blob/95d07c2173991ec6337ce9eb649f67a81d46feba/.github/workflows/atomic.yml
