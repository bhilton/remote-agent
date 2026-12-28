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
- Windows: the runner creates the command suspended, puts it into a job
  object of its own and then lets it run, so that the command starts nothing
  outside the job. A process cannot leave the job. The job is not set to end
  its processes when the runner closes it, because leftover processes can be
  kept ([ADR 0018](0018-leftover-child-processes.md)).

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
- Windows: terminate the job object.

A grace period of zero skips the graceful request. After a kill the runner
waits up to ten seconds for the tree to be gone and then records the outcome
in any case.

**The record.** The runner records when it began to stop the process and
why, whether it had to kill, and the end. The exit code of the command is
recorded only when the command ended before the kill.
[ADR 0031](0031-stop-deadline-and-leftover-contract.md) says how a client
sees this.

**Attributing an exit.** Grace expiry authorizes force. It does not
establish how the command ended. The command can exit while the runner
[records the kill](../experiments/2026-12-windows-stop-exit.md). Check
again for a wait result after writing that event and before forcing the
tree. On Windows, keep the handle opened to assign the suspended command
to the job. A signalled handle also proves exit before force, even if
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
- **Forced kill only on Windows.** Simple, but a test gets no chance to flush
  logs or release hardware.
- **A break event to a process group of the command** (`CREATE_NEW_PROCESS_GROUP`
  and the group's ID). It spares the runner from receiving the event, but it
  disables Ctrl+C in the command and does not reach a process that the
  command puts into another group.
- **Ending the job when the runner closes it** (`KILL_ON_JOB_CLOSE`). It
  would end the tree even when the runner crashes, but also the processes
  that a request asks to keep.

## Consequences
- The process record says whether the process stopped within the grace period
  or had to be killed.
- Many programs ignore one or both Windows requests and will always be killed
  after the grace period.
- On Windows, a stop request ends the program that a script is running at
  that moment, and the script goes on from there. The rest of the script
  runs until it ends or the grace period has passed. A client that needs a
  script to stop at once uses a grace period of zero, or starts the program
  with `argv` instead (Q50).
- With process-group tracking, a child that leaves the group escapes
  stop, deadline and leftover cleanup (Q51).
- On Windows, a program that was given a console of its own does not receive
  the break event, and a process that something else started for the command,
  such as a service, is not in the job.
- Not measured on a real machine: Windows 10 itself, and programs with
  windows in an interactive desktop session (Q52).
