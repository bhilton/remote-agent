# 0025. The runner is started detached from the agent

- **Status:** accepted
- **Date:** 2026-12-07

## Context
A tracked process must keep running when only the agent restarts (REL-4,
ADR 0003), and its runner must keep tracking it meanwhile (ADR 0009). The
runner is a child of the agent, so everything that ties a child to its parent
has to be cut when the runner is started. On Unix that is the terminal and the
process group. On Windows it is the console and, where there is one, the job
object. The plan asked for a spike on Windows before the runner was designed,
because the shape of the runner depends on the answer.

The only Windows machine available to the project today is the hosted CI
runner, which is Windows Server and not Windows 10 (ADR 0022).

## Decision
The agent starts every runner through `internal/detach`.

**Unix.** The runner is started in a session of its own. It has no controlling
terminal and is its own process group. Signals that a terminal sends to the
agent's process group, and the hang-up when that terminal closes, do not reach
it.

**Windows.**
- The runner is created with `CREATE_NO_WINDOW`. It gets a console of its own
  that has no window. Ctrl+C, Ctrl+Break and closing the agent's console do
  not reach it. The command the runner starts inherits this console, so a
  console program does not open a visible window of its own.
- The runner is created with `CREATE_BREAKAWAY_FROM_JOB`, which takes it out
  of the job object the agent is in, if there is one. When that job does not
  permit leaving, Windows refuses to create the process, and the agent starts
  the runner again without the flag. The runner then stays a member of the
  job.
- After the start the agent asks Windows whether the runner is in any job. If
  it is, the agent logs one warning: whatever terminates that job also ends
  the tracked processes.

**Both.** The runner's stdin and stdout are the null device. Its stderr is the
file `runner.log` in the process directory. The runner holds none of the
agent's other open files or sockets, and no pipe to the agent.

## What was measured
The tests in `internal/detach` start the test binary as a stand-in agent, which
starts a stand-in runner through the same code the agent uses and an ordinary
child as a control. They ran on hosted CI on 2026-12-07.

| What was done to the agent | Ordinary child | Runner |
|---|---|---|
| Windows: killed | keeps running | keeps running, then starts a command and records the result |
| Windows: break event on its console | dies | not reached; finishes its work |
| Windows: its job terminated, job permits leaving | dies | not a member of the job; finishes its work |
| Windows: its job terminated, job forbids leaving | dies | started as a member of the job; dies |
| Linux, macOS: its process group killed | dies | keeps running; finishes its work |
| Linux, macOS: interrupt and hang-up to its process group | dies | not reached; finishes its work |

On every system the port the agent listened on could be bound again while the
runner was still alive, so the runner holds no copy of the listening socket.

The hosted Windows machine runs every job step inside a job object that
nothing may leave and that is not terminated as a whole. On that machine every
runner is therefore a member of a job, the agent logs the warning, and the
runner still outlives a killed agent. The acceptance suite checks that end to
end: it kills an agent while a process runs and reads the outcome from an agent
started afterwards.

## Alternatives considered
- **`DETACHED_PROCESS`, a runner with no console.** The command would then get
  a new console each time, with a visible window, unless the runner passed
  `CREATE_NO_WINDOW` for it. The runner would also have no console whose code
  page it can set for the command ([ADR 0026](0026-script-files.md)), and no
  console to send a break event from when stopping is built
  ([ADR 0014](0014-stopping-a-process.md)).
- **`CREATE_NEW_PROCESS_GROUP` in addition.** Not needed to separate the
  runner, which has its own console. It would also switch off Ctrl+C handling
  in the runner and in everything it starts.
- **Asking another component to start the runner** (a service, the task
  scheduler), which would escape any job. It needs a second long-running
  component (ADR 0003) or privileges the agent may not have (PRIV-1).
- **Unix: forking twice.** It makes the runner a child of the init process
  straight away. The agent would then not be told when a runner ends and
  would have to look at the records at intervals even for runners it started
  itself.

## Consequences
- The runner stays a child of the agent while the agent lives. The agent is
  told when it ends, which is how a waiting client learns of the end at once
  ([ADR 0028](0028-output-by-offset.md)).
- **A job object that forbids leaving is a limit the agent cannot lift.** A
  deployment must not start the agent inside a job that is terminated as a
  whole unless that job permits leaving it. This applies to the Windows
  launcher (ADR 0006, M6), which must start the agent accordingly, and to a
  scheduled task or a service wrapper that puts what it starts into a job.
- Each runner on Windows has a console host process of its own.
- Not verified, and left for the virtual machines of stage 2: Windows 10
  itself; an agent that the operating system stops, by a service stop, a
  logoff or a shutdown; and a runner started from an agent in an interactive
  desktop session (PROC-7).
- When the user's session ends, Windows ends every process in it, runners
  included. A process is then reported as interrupted, as after a reboot
  (ADR 0023).
