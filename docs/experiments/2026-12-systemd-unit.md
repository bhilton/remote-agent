# The agent under a systemd unit

- **Date:** 2026-12-08
- **Measured:** the agent of commit `e229482` (M0 to M3).
- **Complete source:** commit `6460490a2b36e9511e2f374718b57d0cb86dd415`
  contains `experiments/systemd` and the workflow for all tables below.
- **Status:** measurements. [ADR 0040](../adr/0040-unit-file-keeps-runners-alive.md)
  records the decision about runners. Q66 and Q72 in [design.md](../design.md)
  list what remains open.

**How to use these results.** Experiment A explains why the
[shipped service](../adr/0048-headless-linux-service.md) uses
`KillMode=process` to preserve runners across agent restarts.
The runner does not request a systemd scope. The service delegates
a subtree for [command containment](../adr/0051-linux-command-containment.md).
See the [service lifecycle tests](2026-12-ubuntu-systemd.md) for the
checks against the shipped unit.

Experiment B tested supervision with a stand-in. It did not transfer
exclusive ownership of agent state or demonstrate fallback. The
[release switch design](../adr/0013-self-update.md) requires an idle
agent even when ordinary service restarts can preserve running work.

## 1. Why

The review after M3 ranked two bets highest and marked both "not measured"
([review](../review-2026-12-after-m3.md), section 3):

1. A runner that is detached from the agent's session and process group
   ([ADR 0025](../adr/0025-detaching-the-runner.md)) survives whatever
   restarts the agent (REL-4). systemd does not go by sessions or process
   groups. It keeps every process of a unit in one control group.
2. For an update the old agent starts the new one and exits
   ([ADR 0013](../adr/0013-self-update.md)). systemd watches one main
   process of a unit.

REL-3 names a service as the first way the agent is started, and no test had
run the agent under one.

## 2. How

The program ran as root on a disposable hosted machine. The workflow
kept the report and each row's journal as artifacts. A run failed only
when a measurement could not be taken as planned.

The tables are from runs of 2026-12-08. Every run of the program gave the
same tables for experiments A to C. A run of an earlier version, on a
machine with another hypervisor, gave the same rows in experiment A.
Experiment D was run twice and gave the same rows. Its durations are those
of the first run; the second was within a millisecond of each.

| What | Value |
| --- | --- |
| Operating system | Ubuntu 24.04.5 LTS, x86-64 |
| Kernel | 7.0 |
| systemd | 255 (255.4-1ubuntu8.19) |
| Control groups | the unified hierarchy (cgroup v2) |
| Machine | a virtual machine of the hosted `ubuntu-24.04` image |
| `DefaultTimeoutStopUSec` | 1min 30s |
| `DefaultRestartUSec` | 100ms |
| `DefaultStartLimitBurst`, `DefaultStartLimitIntervalUSec` | 5 in 10s |

Every unit is a system unit, installed under `/run/systemd/system`, and
runs as root unless a row says otherwise. "Default settings" means a unit
with a description and an `ExecStart` line and nothing else: `Type=simple`,
`KillMode=control-group`, `Restart=no`.

## 3. Experiment A: restarting the unit while a process is tracked

A real agent runs as `remote-agent serve --dev --config <file>` with a state
location of its own. One command is started through the API with the Go
client. The experiment waits until the agent reports it `running`, notes the
runner and the command by process ID and start time, does one thing to the
unit, and reads the process again from the agent that runs afterwards. Where
the unit was left stopped, the experiment starts it first.

Two commands, because systemd stops a unit with `SIGTERM` first:
`sleep 3600`, which ends on that signal, and a script that ignores it and
then becomes the same `sleep`. The runner itself ignores `SIGTERM` by design
(`internal/cli`).

In the rows "runner moved to a scope" the experiment asks systemd for a
transient scope unit that takes over the runner and the command, after the
agent has started them. That is the request `systemd-run --scope` makes for
itself. It stands in for an agent that would make the request when it
starts a runner.

| Unit | Done to the unit | Command | Took | Unit right after | Runner | Command | The agent reports afterwards |
| --- | --- | --- | --- | --- | --- | --- | --- |
| default settings | `systemctl restart` | ends on `SIGTERM` | under 1 s | active, running | ended | ended | `exited`, exit code 143 |
| default settings | `systemctl restart` | ignores `SIGTERM` | 90 s | active, running | ended | ended | `interrupted`, `runner_lost` |
| default settings | `systemctl stop`, then `start` | ends on `SIGTERM` | under 1 s | inactive, dead | ended | ended | `exited`, exit code 143 |
| default settings | `systemctl stop`, then `start` | ignores `SIGTERM` | 90 s | failed (result timeout) | ended | ended | `interrupted`, `runner_lost` |
| default settings | `SIGKILL` to the main process | ends on `SIGTERM` | under 1 s | failed (result signal) | ended | ended | `exited`, exit code 143 |
| default settings | `SIGKILL` to the main process | ignores `SIGTERM` | 90 s | failed (result signal) | ended | ended | `interrupted`, `runner_lost` |
| `KillMode=process` | `systemctl restart` | ends on `SIGTERM` | under 1 s | active, running | survived | survived | `running` |
| `KillMode=process` | `systemctl restart` | ignores `SIGTERM` | under 1 s | active, running | survived | survived | `running` |
| `KillMode=process` | `systemctl stop`, then `start` | ends on `SIGTERM` | under 1 s | inactive, dead | survived | survived | `running` |
| `KillMode=process` | `systemctl stop`, then `start` | ignores `SIGTERM` | under 1 s | inactive, dead | survived | survived | `running` |
| `KillMode=process` | `SIGKILL` to the main process | ends on `SIGTERM` | under 1 s | failed (result signal) | survived | survived | `running` |
| `KillMode=process` | `SIGKILL` to the main process | ignores `SIGTERM` | under 1 s | failed (result signal) | survived | survived | `running` |
| `KillMode=mixed` | `systemctl restart` | ends on `SIGTERM` | under 1 s | active, running | ended | ended | `interrupted`, `runner_lost` |
| `KillMode=mixed` | `systemctl restart` | ignores `SIGTERM` | under 1 s | active, running | ended | ended | `interrupted`, `runner_lost` |
| `KillMode=mixed` | `systemctl stop`, then `start` | ends on `SIGTERM` | under 1 s | inactive, dead | ended | ended | `interrupted`, `runner_lost` |
| `KillMode=mixed` | `systemctl stop`, then `start` | ignores `SIGTERM` | under 1 s | inactive, dead | ended | ended | `interrupted`, `runner_lost` |
| `KillMode=mixed` | `SIGKILL` to the main process | ends on `SIGTERM` | under 1 s | failed (result signal) | ended | ended | `interrupted`, `runner_lost` |
| `KillMode=mixed` | `SIGKILL` to the main process | ignores `SIGTERM` | under 1 s | failed (result signal) | ended | ended | `interrupted`, `runner_lost` |
| default settings, runner moved to a scope | `systemctl restart` | ends on `SIGTERM` | under 1 s | active, running | survived | survived | `running` |
| default settings, runner moved to a scope | `systemctl restart` | ignores `SIGTERM` | under 1 s | active, running | survived | survived | `running` |
| default settings, runner moved to a scope | `systemctl stop`, then `start` | ends on `SIGTERM` | under 1 s | inactive, dead | survived | survived | `running` |
| default settings, runner moved to a scope | `systemctl stop`, then `start` | ignores `SIGTERM` | under 1 s | inactive, dead | survived | survived | `running` |
| default settings, runner moved to a scope | `SIGKILL` to the main process | ends on `SIGTERM` | under 1 s | failed (result signal) | survived | survived | `running` |
| default settings, runner moved to a scope | `SIGKILL` to the main process | ignores `SIGTERM` | under 1 s | failed (result signal) | survived | survived | `running` |

Control groups, from `/proc/<pid>/cgroup`:

| Unit | Agent | Runner before | Command before | Survivors afterwards |
| --- | --- | --- | --- | --- |
| default settings | `/system.slice/remote-agent-experiment.service` | `/system.slice/remote-agent-experiment.service` | `/system.slice/remote-agent-experiment.service` | none survived |
| `KillMode=process` | `/system.slice/remote-agent-experiment.service` | `/system.slice/remote-agent-experiment.service` | `/system.slice/remote-agent-experiment.service` | `/system.slice/remote-agent-experiment.service` |
| `KillMode=mixed` | `/system.slice/remote-agent-experiment.service` | `/system.slice/remote-agent-experiment.service` | `/system.slice/remote-agent-experiment.service` | none survived |
| default settings, runner moved to a scope | `/system.slice/remote-agent-experiment.service` | `/system.slice/remote-agent-experiment-runner.scope` | `/system.slice/remote-agent-experiment-runner.scope` | `/system.slice/remote-agent-experiment-runner.scope` |

What the rows show:

- **Under a unit with default settings no tracked process survives
  anything that restarts the agent.** A restart, a stop, and `SIGKILL` to
  the agent alone all end the runner and the command. The last one matters:
  when the main process of a unit ends, for whatever reason, systemd stops
  the unit, and stopping means signalling every process in the control
  group. Q58 assumed that REL-4 would still hold for an agent that is killed
  directly. It does not.
- **What the agent then reports depends on the command, not on what
  happened.** A command that ends on `SIGTERM` is reported `exited` with
  exit code 143. The runner outlives it for the moment it takes to write the
  outcome, because the runner ignores the signal and systemd waits for the
  control group to empty. Nothing in the record says that systemd ended the
  command. A client cannot tell it from a command that was killed by
  something else, or that exits with 143 by itself.
- **A command that does not end on `SIGTERM` holds the unit for the whole
  stop timeout.** The restart took 90 seconds, during which no agent
  served. systemd then killed runner and command (`State 'final-sigterm'
  timed out. Killing.` in the journal), and the next agent reported
  `interrupted` with `runner_lost`. A plain stop ended as `failed` with
  result `timeout`.
- **`KillMode=process` keeps runner and command alive in all three cases**,
  and the agent that starts afterwards picks the process up as `running`.
  They stay in the unit's control group. systemd says so at every stop
  (`Unit process … remains running after unit stopped`) and at every start
  (`Found left-over process … in control group while starting unit.
  Ignoring. This usually indicates unclean termination of a previous run,
  or service implementation deficiencies.`). The manual page systemd.kill(5)
  advises against the setting for that reason.
- **`KillMode=mixed` is worse than the default for the record.** systemd
  sends `SIGTERM` to the agent only and `SIGKILL` to everything else as soon
  as the agent has ended. Every process is reported `runner_lost`, also the
  command that would have ended on `SIGTERM`. Nothing waits 90 seconds.
- **A runner in a scope of its own survives all three**, with the unit at
  default settings, and is reported `running` afterwards. systemd logs no
  warning, because the processes are in a unit of their own
  (`/system.slice/<name>.scope`), which `systemctl` lists and can stop.
- With `KillMode=process` and with a scope, stopping the agent's unit no
  longer stops what the agent tracks. That is what REL-4 asks for, and it is
  also a change for whoever expects `systemctl stop` to leave nothing
  running.

## 4. Experiment B: a main process that starts a successor and exits

The handover of ADR 0013 is not built, so a stand-in plays the agent. It
serves on a fixed port. When told to, it starts a successor in a session of
its own, the way the agent starts a runner, closes its port, waits until the
successor serves on that port, and exits with code 0. Like the agent it
fails at once when the port is taken and ends in an orderly way on
`SIGTERM`. Every instance records what happens to it.

After the old instance has exited, the experiment waits until the unit and
the set of running instances have not changed for five seconds, and then
looks. At the end it stops the unit, to see whether systemd still reaches
whatever serves.

| Unit | The successor | Instances systemd started afterwards | The port is answered by | Unit in the end | Main process for systemd | `systemctl stop` in the end |
| --- | --- | --- | --- | --- | --- | --- |
| `Type=simple`, `Restart=always` | ended on `SIGTERM` | 1 | an instance that systemd started afterwards | active, running | an instance that systemd started afterwards | an instance that systemd started afterwards: ended on `SIGTERM` |
| `Type=simple`, `Restart=no` | ended on `SIGTERM` | 0 | nobody | inactive, dead | none | nothing was running |
| `Type=simple`, `Restart=always`, `KillMode=process` | keeps running | 4 | the successor | failed (result exit-code) | none | the successor: keeps running |
| `Type=simple`, `Restart=no`, `KillMode=process` | keeps running | 0 | the successor | inactive, dead | none | the successor: keeps running |
| `Type=simple`, `Restart=always`, successor started in a scope | keeps running | 4 | the successor | failed (result exit-code) | none | the successor: keeps running |
| `Type=notify`, `Restart=always`, the old instance sends `MAINPID=` | keeps running | 0 | the successor | active, running | the successor | the successor: killed, no orderly stop |
| `Type=notify`, `Restart=always`, as above, and the successor is started through a process that exits | keeps running | 0 | the successor | active, running | the successor | the successor: ended on `SIGTERM` |
| `Type=forking`, `PIDFile=`, `Restart=always`, the successor rewrites the file | keeps running | 0 | the successor | active, running | the successor | the successor: ended on `SIGTERM` |

Control groups:

| Unit | Old instance | Successor |
| --- | --- | --- |
| `Type=simple`, `Restart=always` | `/system.slice/remote-agent-experiment-handover.service` | `/system.slice/remote-agent-experiment-handover.service` |
| `Type=simple`, `Restart=no` | `/system.slice/remote-agent-experiment-handover.service` | `/system.slice/remote-agent-experiment-handover.service` |
| `Type=simple`, `Restart=always`, `KillMode=process` | `/system.slice/remote-agent-experiment-handover.service` | `/system.slice/remote-agent-experiment-handover.service` |
| `Type=simple`, `Restart=no`, `KillMode=process` | `/system.slice/remote-agent-experiment-handover.service` | `/system.slice/remote-agent-experiment-handover.service` |
| `Type=simple`, `Restart=always`, successor started in a scope | `/system.slice/remote-agent-experiment-handover.service` | `/system.slice/remote-agent-experiment-successor-generation-2.scope` |
| `Type=notify`, `Restart=always`, the old instance sends `MAINPID=` | `/system.slice/remote-agent-experiment-handover.service` | `/system.slice/remote-agent-experiment-handover.service` |
| `Type=notify`, `Restart=always`, as above, and the successor is started through a process that exits | `/system.slice/remote-agent-experiment-handover.service` | `/system.slice/remote-agent-experiment-handover.service` |
| `Type=forking`, `PIDFile=`, `Restart=always`, the successor rewrites the file | `/system.slice/remote-agent-experiment-handover.service` | `/system.slice/remote-agent-experiment-handover.service` |

What the rows show:

- **Under `Type=simple` the handover as designed never completes.** When
  the old instance exits, systemd takes the service to have ended and sends
  `SIGTERM` to what is left in the control group, which is the successor.
  With `Restart=always` systemd then starts an instance of its own from the
  unit's command, about a quarter of a second after the exit, and that one
  serves. With `Restart=no` nothing serves afterwards, and the unit counts
  as stopped normally, not as failed.
- **A successor that systemd cannot end is a successor systemd does not
  know.** With `KillMode=process`, or with the successor started in a scope,
  it keeps running and serving. systemd has no main process for the unit.
  With `Restart=always` it starts a second instance beside the successor.
  The stand-in fails on the taken port, so systemd starts it four times and
  then gives up (`Start request repeated too quickly`), and the unit ends
  `failed`. A stop of the unit does not reach the successor in either case.
- **The real agent would do more than fail on the port.** It settles
  unfinished processes and applies the age limit before it binds
  (`internal/agent/agent.go`), and nothing keeps two agents from one state
  location (review, section 9). This part is from reading, not measured.
- **systemd follows the successor when it is told to, in two ways.**
  - `Type=notify`: the old instance sends `MAINPID=<successor>` on the
    notification socket before it exits. The default `NotifyAccess=main`
    is enough, since the old instance is the main process when it sends.
    The unit stays active with no restart, and the successor is the main
    process.
  - `Type=forking` with `PIDFile=`: the successor writes its process ID to
    the file before the old instance exits. systemd reads the file again
    when the main process ends and takes the successor.
- **With `Type=notify` the successor must be a child of systemd before it
  is named.** Started directly, it is still a child of the old instance
  when the message arrives. systemd accepts it and logs `Supervising process
  … which is not our child. We'll most likely not notice when it exits.` A
  later stop of the unit then killed it with `SIGKILL` at once, with no
  orderly stop. Started through a process that exits, so that process 1
  becomes its parent first, there is no warning and the stop is orderly. The
  `Type=forking` row needs no such step: systemd reads the PID file only
  after the old instance has ended, and the successor is an orphan by then.

## 5. Experiment C: what a unit of a standard user may ask for

Moving a runner into a scope is a request to systemd, and root may make it.
The agent must also run as a standard user (PRIV-1). The experiment creates
a user with no group but its own and runs each request as that user, inside
a system unit with `User=`.

| What was tried | Result |
| --- | --- |
| `systemd-run --scope`: a scope from the system manager | refused: Failed to start transient scope unit: Interactive authentication required. |
| `systemd-run --user --scope` while the user has no user manager | refused: Failed to connect to bus: No such file or directory |
| `systemd-run --user --scope` once lingering is enabled for the user, which starts a user manager | works |
| Stopping a unit of that user after its command started a program with `systemd-run --user --scope` | the program was in `/user.slice/user-<uid>.slice/user@<uid>.service/app.slice/run-r<id>.scope`, the unit in `/system.slice/remote-agent-experiment-rights.service`; after the stop the program still runs |

What the rows show:

- The system manager refuses a standard user. Only a policy that grants the
  right would change that (polkit, not measured).
- A user manager grants it. A user who is not logged in has one only when
  lingering is enabled for that user (`loginctl enable-linger`, once, as
  root). A system unit also has to be told where the user manager is: the
  experiment set `XDG_RUNTIME_DIR` and `DBUS_SESSION_BUS_ADDRESS` for the
  unit.
- A process that a system unit of that user moved into such a scope left
  the unit's control group and survived a stop of the unit. This row used
  `sleep` for both parts, not the agent.

What each way of keeping a runner alive needs:

| Way | Needs |
| --- | --- |
| `KillMode=process` | One line in the unit file, written by whoever installs the unit. Nothing while the agent runs. |
| A scope from the system manager | The agent runs as root, or a policy grants its user the right. |
| A scope from the user manager | Lingering for the agent's user, enabled once by root, and `XDG_RUNTIME_DIR` in the unit. Experiment C also set `DBUS_SESSION_BUS_ADDRESS`; the request of experiment D did not need it. |

## 6. Experiment D: a process that asks for a scope of its own

Experiment A moved the runner into a scope from outside. Here a stand-in
for the runner makes the request itself, which is what
[ADR 0036](../adr/0036-runner-scope-under-systemd.md) proposed for the
runner. It is a Go program, built without cgo, that connects to systemd with
`github.com/godbus/dbus/v5`, calls `StartTransientUnit` with its own process
ID, and reads `/proc/self/cgroup` until that names the scope, for at most
five seconds. The scope is given `CollectMode=inactive-or-failed`. The
stand-in ignores `SIGTERM`, as the runner does, and then starts `sleep 3600`
as its command.

A stand-in for the agent is the main process of a unit with default
settings. It starts the runner stand-in in a session of its own through
`internal/detach`, the way the agent starts a runner, and stays until it is
stopped.

A runner in a scope it asked for, as root over the system bus:

| Done to the unit | Took | Unit right after | Runner | Command |
| --- | --- | --- | --- | --- |
| `systemctl restart` | under 1 s | active, running | survived | survived |
| `systemctl stop` | under 1 s | inactive, dead | survived | survived |
| `SIGKILL` to the main process | under 1 s | failed (result signal) | survived | survived |

Control groups, the same in all three rows but for the number in the name
of the scope:

| Agent | Runner before its request | Runner after its request | Command | Survivors afterwards |
| --- | --- | --- | --- | --- |
| `/system.slice/remote-agent-experiment-selfscope.service` | `/system.slice/remote-agent-experiment-selfscope.service` | `/system.slice/remote-agent-experiment-selfscope-<n>.scope` | `/system.slice/remote-agent-experiment-selfscope-<n>.scope` | `/system.slice/remote-agent-experiment-selfscope-<n>.scope` |

The request as root, 20 times on each way to reach the system manager, each
by a fresh process inside a unit of its own:

| Way | Worked | Connecting: median | Connecting: largest | Request until in the scope: median | Request until in the scope: largest |
| --- | --- | --- | --- | --- | --- |
| The system bus | 20 of 20 | 0.9 ms | 1.2 ms | 3.4 ms | 3.8 ms |
| systemd's own socket, `/run/systemd/private` | 20 of 20 | 1.7 ms | 2.1 ms | 3.6 ms | 4.1 ms |

The request by a standard user, inside a system unit with `User=`:

| What was tried | Result | Control group afterwards |
| --- | --- | --- |
| The system bus | refused: `org.freedesktop.DBus.Error.InteractiveAuthorizationRequired`: Interactive authentication required. | unchanged |
| The user's bus while the user has no user manager | could not connect: there is no socket at `/run/user/<uid>/bus` | unchanged |
| The user's bus once lingering is enabled | works | `/user.slice/user-<uid>.slice/user@<uid>.service/app.slice/remote-agent-experiment-selfscope-<n>.scope` |
| The user manager's own socket, with lingering enabled | works | `/user.slice/user-<uid>.slice/user@<uid>.service/app.slice/remote-agent-experiment-selfscope-<n>.scope` |

Once the experiment had killed the survivors of the first table, each of
the three scopes was gone from `systemctl list-units --all`.

What the rows show:

- **The request can be made from inside a Go program without cgo**, and
  what the program starts afterwards is born in the scope.
- **A runner that asked for itself survives all three**, with its command,
  as the runner that was moved from outside did in experiment A.
- **The request costs a few milliseconds for each process:** about one to
  connect and under four until the process finds itself in the scope, with
  little spread over 20 requests. That is on a hosted virtual machine with
  nothing else to do, and says little about a loaded system under test.
- **Root can reach the system manager in two ways.** The system bus was not
  the slower one. systemd's own socket needs no bus daemon, and is an
  interface systemd keeps for its own tools.
- **A refusal has a name a program can test for.** The system manager
  answers a standard user with
  `org.freedesktop.DBus.Error.InteractiveAuthorizationRequired`. Without a
  user manager there is nothing to connect to.
- **With lingering, a standard user gets the scope from the user manager**,
  and `XDG_RUNTIME_DIR` in the unit was enough to find it. The scope then
  lies under that user's manager, not under `system.slice`.
- **An empty scope leaves nothing behind**, also when its processes were
  killed.

## 7. Not measured

These limits apply to the four experiments here. Separate ARM64 runs
covered [orderly shutdown](2026-12-ubuntu-graceful.md) and
[unattended service startup](2026-12-ubuntu-service-boot.md).

- A user unit, where a user manager and not the system manager runs the
  agent.
- A desktop session (PROC-8): an agent started inside a graphical login, the
  scope of that session, and what a logout does.
- Real hardware, ARM64, another distribution, another version of systemd,
  and a machine with the older control group hierarchy.
- A shutdown or reboot while a runner is in a scope or left over in the
  unit's control group, and how long systemd then waits for a command that
  ignores `SIGTERM`.
- The runner of the agent itself making the request for a scope, what it
  does when the request is refused, and the agent as a standard user under
  a unit. Experiment A moved the runner from outside, and experiments C and
  D used stand-in programs.
- A policy that lets a standard user ask the system manager, and
  `Delegate=`.
- The real handover, which is not built: the fallback, where the old agent
  resumes, and a second handover from a successor. The stand-in also pauses
  half a second after `MAINPID=` instead of waiting for systemd to confirm.
- `Type=forking` for a unit that does not run as root, where systemd is
  stricter about who may write the PID file.
- The resource accounting of the unit, and what the out-of-memory handling
  of systemd does to a unit whose control group holds the tracked commands.
- Windows: a service stop, a logoff and the launcher (Q47, Q52).

## 8. Running it again

The experiment program is only available in Git history. Use a separate
checkout on a disposable Linux machine with systemd. For the 18 restart rows
with default settings, `KillMode=process` and `KillMode=mixed`, build at
commit `85dc9b4`. This revision contains the smaller restart experiment
and a later agent than the one measured. The program installs a temporary unit under
`/run/systemd/system` as root.

```sh
go build -o remote-agent ./cmd/remote-agent
go build -o systemd-experiment ./experiments/systemd
sudo ./systemd-experiment run -agent ./remote-agent -report report.md -logs logs
```

To repeat the scope rows of A or experiments B through D, build both
programs at the complete source commit above and use the same command.
That version also creates a user and enables lingering for it.
