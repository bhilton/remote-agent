# 0014. How a process is stopped

- **Status:** accepted
- **Date:** 2026-12-07

## Context
An interrupt or a passed deadline asks the process to stop gracefully, then
force-kills the tracked tree after a per-process grace period (PROC-5,
PROC-6). Linux has termination signals. Windows has no single equivalent.

## Decision
The runner carries out the stop. It learns of a client's request through a
file ([ADR 0029](0029-runner-lock-and-control-files.md)) and measures the
deadline itself, from the start of the command, on a clock that does not
jump when the system clock is set. A deadline therefore applies while the
agent is down.

**Keeping track of the tree.**
- Linux with `cgroup` selected: start the command in a private cgroup v2
  subtree. Changing process groups or starting a session leaves it inside
  that subtree. [ADR 0051](0051-linux-command-containment.md) defines the policy and rollout.
- Linux with `process_group` selected and macOS: start the command in its
  own process group. Only processes that remain in the group are tracked.
- Windows: create the command suspended in its own job with
  `PROC_THREAD_ATTRIBUTE_JOB_LIST`. Pass only the standard streams in
  the handle list. Refuse creation if placement fails. Never retry
  outside the job. A process cannot leave the job. For the default
  `leftover_children: stop`, set `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`
  before assignment. Fail the launch if the limit cannot be set. Keep
  the only job handle private to the runner so that even abrupt runner
  loss closes the last handle and Windows terminates assigned processes.
  Leave the limit off for `keep` so that a normal close can release
  helpers ([ADR 0018](0018-leftover-child-processes.md)).
  Resume the returned primary thread only after the handles needed to
  supervise the command are ready. If setup fails, terminate the suspended
  command by handle even with `keep` and report the launch failure.

**Graceful stop request.**
- Linux cgroup: send `SIGTERM` to members, guarding against PID reuse.
- Process group: send `SIGTERM` to the group.
- Windows, to console programs: a break event (`CTRL_BREAK_EVENT`) to every
  process on the runner's console. The runner has a console of its own
  without a window ([ADR 0025](0025-detaching-the-runner.md)), and the tree
  inherits it, so the event reaches the tree and the runner, which ignores
  it. The command is not started in a process group of its own: Windows
  turns Ctrl+C handling off for such a group, which would change how the
  command behaves.
- Windows, to programs with windows: a close message (`WM_CLOSE`), posted to
  every top-level window that belongs to a process in the job.

**Forced kill after the grace period.**
- Linux cgroup: use `cgroup.kill` on the command subtree and check
  `populated` in `cgroup.events` for completion.
- Process group: send `SIGKILL` to the group.
- Windows: terminate the job object. A failed accounting query cannot
  establish that the job emptied. Keep checking within the existing wait
  and escalate when grace expires without confirmation, even for `keep`.

A grace period of zero skips the graceful request. After force the runner
waits up to ten seconds for the tree to drain. If the command's wait
result is still outstanding, it allows another ten seconds to collect it.

**The record.** The runner records the stop reason and time, any decision
to escalate and the final outcome. Preserve the exit code when
the runner can attribute it to the command as described below.
[ADR 0031](0031-stop-deadline-and-leftover-contract.md) says how a client
sees this.

**Attributing an exit.** Grace expiry authorizes force. It does not
establish how the command ended. The command can exit while the runner
[records the kill](../experiments/2026-12-windows-stop-exit.md). Check
again for a wait result after writing that event and before forcing the
tree. On Windows, wait on the process handle returned by creation and
keep a separate duplicate for the check before force. Closing the
observation handle must be safe even if the wait outlasts the runner's
collection limit. A signalled handle also proves exit before force, even if
the waiter has yet to deliver the status. Looking up the PID again could
identify a different process.

Keep any code known to precede force. For a result collected later,
keep it if the status rules out the runner's force. On Unix only death
by SIGKILL matches, so an ordinary exit with code 137 is distinguishable.
On Windows the job termination code is 1. A different choice would still
overlap a valid command exit. If an exit races the force operation and
its status matches without independent evidence of earlier exit, omit
the code. This avoids reporting a runner-supplied code as the command's.

## Measurements
In the [runner loss experiments](../experiments/2026-12-workload-supervision.md#windows-job-lifetime)
on Windows Server 2022 and 2025, the command and child both exited
after runner loss with the limit enabled. An extra job handle delayed
termination until it closed.

Measured by the tests of `internal/runner` on a hosted Windows Server
machine, where every process is in a job object that nothing may leave:

- A console program that handles the break event ends by itself, with its
  own exit code, about a quarter of a second after the request. That is the
  interval at which the runner looks for requests.
- A program that the command started in a process group of its own receives
  the break event too.
- A program with a window that ignores the break event ends when its window
  is closed, in the same time.
- A program that ignores both is killed when the grace period has passed.
- Leftover processes are counted and stopped, and kept when the request says
  so, also after the runner has exited.
- **The command interpreter does not stop a script.** `cmd.exe` receives the
  break event together with the program it is running. That program ends.
  The interpreter then asks "Terminate batch job (Y/N)?", reads the end of
  its input as the answer, and goes on with the next line of the script.

## Alternatives considered
- **Assign a suspended process after creation.** This protects against a
  command starting children outside the job, but a runner crash can
  strand the suspended process. The [creation trials](../experiments/2027-01-atomic-windows-job.md)
  reproduce that failure and show why the native launcher must preserve
  Go's working-directory and extension lookup rules.
- **Forced kill only on Windows.** Simple, but a test gets no chance to flush
  logs or release hardware.
- **A break event to a process group of the command** (`CREATE_NEW_PROCESS_GROUP`
  and the group's ID). It spares the runner from receiving the event, but it
  disables Ctrl+C in the command and does not reach a process that the
  command puts into another group.
- **One job policy for all commands.** Always killing on close prevents
  intentional retention. Never killing on close leaves even ordinary
  commands running after a runner crash.

## Consequences
- Windows job closure is a backstop. The runner still handles stops and
  deadlines under either policy. Abrupt runner loss allows no graceful
  request. With `keep`, either a suspended or a running command can
  outlive its runner. An interruption record cannot establish that all
  processes are gone.
- The runner records escalation before force so [recovery](0052-linux-cgroup-recovery.md)
  can skip a second grace period. The event cannot establish cause of exit.
- Programs that ignore both Windows requests can require escalation
  after the grace period.
- On Windows, a batch script can continue after the program handling
  the break event exits. Use zero grace for immediate force or `argv`
  to run the program directly (Q50).
- With process-group tracking, a child that leaves the group escapes
  stop, deadline and leftover cleanup (Q51).
- On Windows, a program that was given a console of its own does not receive
  the break event, and a process that something else started for the command,
  such as a service, is not in the job.
- Not measured on a real machine: Windows 10 itself, and programs with
  windows in an interactive desktop session (Q52).
