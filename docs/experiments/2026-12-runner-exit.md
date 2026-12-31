# Runner exit during restart tests

The [Ubuntu x86-64 push job](https://github.com/bhilton/remote-agent/actions/runs/51159434311/attempts/1)
at `f5d47fb` reported a running command after a simulated reboot.
The log omitted lock state, so the cause of that hosted failure remains
unknown. The portable suite reproduced the symptom on Ubuntu ARM64
with an unchanged agent.

## What the tests must establish

In `TestProcessIsInterruptedByAReboot` (REL-2) and
`TestRunnerLostWhileTheAgentIsDown` (REL-4, PROC-2), the original agent
must have exited and the runner must have released
[`runner.lock`](../adr/0029-runner-lock-and-control-files.md) before
the replacement starts. A kill request can return before exit. The
command writes its own completion marker independently of the runner.

Both [restart tests](../../acceptance/process_restart_test.go) use
`killRunnerAndWait` to check that the existing lock is held before the
kill, then acquire and release it before starting the replacement.
The first lookup must report `interrupted` with reason `reboot` for
the simulated boot change or `runner_lost` for the same boot. Retrying
that lookup could hide delayed recovery.

## Reproduction

The unmodified reboot test passed 600 times. In 800 further runs with
nonblocking lock probes, the lock was still held immediately after
the kill request 649 times. It was free by the command's completion
marker in all 800.

Using a temporary Go test overlay, attach a debugger to the runner
before killing the agent and stop at Linux's `PTRACE_EVENT_EXIT`.
Hold the runner there through the first lookup. All 20 reboot runs
reported `running`. After release, the next lookup returned
`interrupted` with reason `reboot`. Releasing the lock before restart
gave the expected first response in all 20 controls.

With no debugger, pin the runner to a busy CPU at idle scheduling
priority and the harness to another CPU. One of 60 runs reproduced
the failure. The command marked completion after 20.5 ms and the
runner lock was still held after the first lookup at 42.6 ms.

For a repeatable comparison of both tests, hold the runner at the
exit stop for 250 ms, then resume it independently of the harness.
At `f5d47fb` both tests returned `running` in all three trials each.

With the lock checks in place, both tests passed 120 trials each under
the same delay. A 120 ms helper allowance triggered the expected lock
timeout in both cases. Removing the lock file or replacing
it with an unlocked file before the initial probe failed both cases
before the kill. The missing file remained absent.

Run each build from its own directory. One trial during concurrent
bundle extraction timed out waiting for the command to publish its
runner PID, before the debugger attached. The comparison above used
a fully extracted bundle with no concurrent writes to the binaries.
