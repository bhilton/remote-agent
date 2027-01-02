# Running a diagnostic after a tool timeout

2027-01-02 UTC · PROC-2, PROC-5, PROC-6, PROC-11, FILE-1, QA-1 · [ADR 0057](../adr/0057-workload-reference.md)

**A plugin can run a diagnostic after a verified tool timeout and still
fail the test.** Keep that choice in the workload. The agent sees one
command. An agent stop targets the whole phase, including B.
The default sample should keep rejecting unexpected timeouts.

## Results

The [first run] and [repeat] covered Ubuntu 24.04 x86-64 and ARM64, Windows Server
2022 and windows-latest. All 48 cases across the two runs matched these
observations. The repeat also verified distinct Linux cgroups for A
and B and checked the corrupt bytes returned through the client.

| Case | C ran | Run exit | Framework evidence verdict |
| --- | --- | --- | --- |
| Unchanged duration baseline | Yes | 0 | Passed |
| Timeout with the original rejection policy | No | 1 | Failed |
| Timeout with diagnostic continuation | Once | 1 | Failed |
| Delete A's report before SDK consumption | No | 1 | Indeterminate |
| Corrupt A's report before SDK consumption | No | 1 | Indeterminate |
| Kill A's exec supervisor with both tools active | No | 1 | Indeterminate |

In both timeout policy cases A required force and reported confirmed
cleanup. In the continuation case B and its child answered the new
challenge, neither recorded a stop, and B and C exited successfully
without force. The full evidence still showed A's failure. In the last
three cases the command failed and the framework lacked a trustworthy
tool outcome. None of the six outer commands timed out or recorded a stop.

## What changed between cases

The [nested trial](2026-12-nested-timeouts.md) used synthetic supervisors.
Here the installed Python client contacted a local agent over mutual TLS.
Each case deployed the Go reference binary into a fresh attempt and called
`prepare` against a loopback manifest publisher before `run`. The project
included the real SDK and sample tools. The experiment varied the plugin
and told the framework evidence collector which mode to expect for A.
The SDK, executor and agent were unchanged.

A and B each start a child. A's child resists graceful shutdown.
The original [plugin](../../examples/workload/reference/plugin.py)
requests three seconds of work from A. In the rejection control only
the mode changes. Three seconds is now a maximum. Reaching that limit
fails A even if the main tool process exits voluntarily during shutdown.

The diagnostic variant changes only the admission condition before C.
The entry counter and final failure marker run after admission.
The SDK must return a validated timeout result from a successful
`workload exec`. The plugin
checks A's failure, sends a fresh challenge to B and its child, checks
both replies and stop markers, then calls C. After B finishes, the plugin
records the reason for failure and exits unsuccessfully. An exception
from the SDK bypasses the continuation.

## Independent checks

The [observer] pinned the outer command, plugin, both supervisors,
tools, children and intervening launchers before the fault. It used
Linux pidfds or Windows process handles. In the diagnostic case it
checked A's pinned processes had exited and B's were still live before
the plugin published its pre-C marker. The plugin never waited for the
observer. Missing that window fails the trial. A unique file per entry
to the instrumented C counted invocations independently of result files.

The controller checked command exit, stop and deadline separately from
operation evidence. The observer checked all original handles for exit
after each attempt. All eight pinned Linux processes and all thirteen
pinned Windows processes exited in each case. Linux also reported
confirmed outer cgroup cleanup.
On Windows a failed attempt still requires independent verification or
withdrawal before reuse. The handles cover observed processes only.

## Replay and limits

Use the [probe] and [workflow] on disposable workers. The workflow
runs on pushes to `experiment/recoverable-timeout`. It
builds the executor, packages the managed interpreter and uv, and runs
`TestFrameworkProbe` with delegation on Linux. For the two file faults,
a test hook checks the valid report first and then damages it immediately
before the SDK reads it. The supervisor death case uses the original
handle to kill the direct child of the plugin on A's ancestry path.

This exercises a trusted plugin with known tools. It does not establish
that arbitrary tools tolerate continuation, that device state is clean
or that Windows 10 behaves identically. Keep independent device checks
and the [framework reuse rules](../framework-integration.md#decide-whether-to-reuse-the-target).

[repeat]: https://github.com/bhilton/remote-agent/actions/runs/53255522352
[first run]: https://github.com/bhilton/remote-agent/actions/runs/53255284270
[probe]: https://github.com/bhilton/remote-agent/blob/5327771287896c698ea72a322445478ab9f7a76f/examples/workload/probe.py
[observer]: https://github.com/bhilton/remote-agent/blob/5327771287896c698ea72a322445478ab9f7a76f/examples/workload/probe_handles.py
[workflow]: https://github.com/bhilton/remote-agent/blob/5327771287896c698ea72a322445478ab9f7a76f/.github/workflows/timeout.yml
