# Two workload policies through one controller

January 2, 2027. Investigation for PROC-3, PROC-5, PROC-6 and LOG-2.
This tests the division of responsibility between the workload and the
framework. It introduces no event contract or deployment requirement.

## What changed between programs

A publisher built two projects from one plugin template. The only
source difference was whether reaching A's 4.5-second limit completed
a requested duration or failed a tool timeout. Each project had its
own manifest and digest. The controller received those inputs and used
the same submission, follow, deadline, evidence and verdict code. Only
the workload and the independent test observer knew the tool policy.

The [timeout trial](2027-01-recoverable-timeout.md) had configured the
collector for A. Here the trial controller used the installed Python
client over mutual TLS and the reference prepare and run supervisor.
It substituted a common run collector for the reference sample's
operation checks. Each attempt used a fresh workspace and real Go
executor. The shipped examples have no such generic collector.

The plugin appended one JSON array per line with an attempt ID,
sequence number, event kind and detail. The trial allowed progress
after failure and rejected a subsequent passing terminal event.
The [write and verify format](../workload-events.md#example-format)
requires a terminal event immediately after failure. It stays specific
to that example.

## How we checked overlap

- B and its child started first. On the first progress event a separate
  callback process recorded its entry and either saved events or blocked
  indefinitely. Its monotonic timestamp had to precede the plugin's
  marker immediately before scheduling A. All processes shared a host.
  The plugin waited a fixed interval and never read the callback marker.
- A separate observer checked that the controller had consumed both
  progress events while the executor, plugin, supervisors, tools and
  children were alive. It pinned processes using Linux pidfds or Windows
  handles and checked ancestry. The supervisor loss case killed only
  A's supervisor at this point.
- In uninterrupted runs A's supervisor had to report confirmed cleanup.
  The observer checked A's exit and B's survival before continuation.
  The plugin required fresh replies from B and its child before running
  C. A unique file per entry counted executions of C.
- The controller cancelled live follow after observing completion,
  checked the live byte prefix against a final file read and supplied
  any remaining lines to the callback. The observer compared the file
  directly, checked ordered events against operation results and queried
  command status again. It required all pinned processes to exit.

## Results

All 32 cases met their expectations. Each row ran once per program
on Ubuntu 24.04 x86-64 and ARM64, windows-2022 and windows-latest.

| Callback and intervention | Duration program | Timeout program | C per attempt | Delivery |
| --- | --- | --- | --- | --- |
| Healthy | Passed, exit 0 | Failed, exit 1 | 1 | Complete |
| Blocked | Passed, exit 0 | Failed, exit 1 | 1 | Unknown |
| Blocked, A's supervisor killed | Indeterminate, nonzero exit | Indeterminate, nonzero exit | 0 | Unknown |
| Blocked, controller deadline | Indeterminate, stopped | Indeterminate, stopped | 0 | Unknown |

Only a complete passing workload with a successful command and
satisfactory cleanup counted as success. In both interrupted cases
the file ended after the two progress events. There was no terminal
verdict. The framework could reject the attempt without inventing
a workload result.

The controller requested a stop at its four-second budget, well
before the remote command timeout. Across eight deadline cases it
observed completion 4.017 to 4.457 seconds after starting its clock.
These loopback observations establish overlap with the stall. They
do not set a latency target.

**Keep the cleanup recheck.** In 13 of 16 Linux runs the first
finished record had unconfirmed cleanup. All eight ARM64 and five
x86-64 attempts needed a later observation to confirm it. All 16
ended confirmed. The observer saw all eight pinned processes per
Linux run and all 13 per Windows run exit.

## Limits and recommendation

Keep tool policy and proof of safe continuation in the workload.
The framework can enforce a command deadline, check ordered events
and report callback delivery separately. This comparison identified
no missing agent or client operation.

The callback had 0.5 seconds to exit after input closed. The parent
killed a stalled worker and allowed five seconds to reap it. The
entire fixture fit in a 2 KiB budget. A larger stream can fill a pipe
and block its writer. This experiment does not cover that case,
blocked kernel I/O, external callback effects or safe replay. See
[stalled evidence](2027-01-stalled-evidence.md) for separate controls.

Both programs share a template and SDK. This isolates policy changes
and leaves other event formats and independently developed workloads
untested. Windows exposes no agent cleanup field. The handles establish
exit only for observed processes. Hosted Windows Server runs leave
Windows 10 qualification open. Neither platform establishes device
health or readiness for another test.

## Replay

Use the [archived harness](https://github.com/bhilton/remote-agent/tree/1551e8de1e155aac9fdc34f111596972cc96b5a8/examples/workload)
and [workflow](https://github.com/bhilton/remote-agent/blob/1551e8de1e155aac9fdc34f111596972cc96b5a8/.github/workflows/two.yml)
on disposable hosts. The workflow triggers on a push to
`experiment/two-workloads`. It builds the executor, packages a managed
Python and uv for local HTTP download, installs the client wheel and
runs `TestFrameworkProbe` under delegated systemd or Windows jobs.
Each PASS line gives policy, intervention, outcome, exit code, verdict,
delivery, pinned count, initial and final cleanup, and seconds from
before run submission through completion observation.

The [first run](https://github.com/bhilton/remote-agent/actions/runs/53265166921)
required identical process snapshots and stopped on both Linux jobs.
The [repeat](https://github.com/bhilton/remote-agent/actions/runs/53265366298)
required every field except cleanup to match and checked final cleanup
against the framework's reconciled result. See [cleanup after
completion](../architecture.md#stopping-and-cleanup).
