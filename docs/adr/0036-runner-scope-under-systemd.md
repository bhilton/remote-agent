# 0036. Under a systemd service a runner asks for a scope of its own

- **Status:** superseded by [0040](0040-unit-file-keeps-runners-alive.md)
- **Date:** 2026-12-08

The scope design never shipped. The [measurement record](../experiments/2026-12-systemd-unit.md)
identifies the commit containing the complete scope experiments and their
D-Bus dependency.

## Context
A tracked process should keep running when only the agent restarts (REL-4),
and a service is the first way the agent is started (REL-3). The working
assumption for Linux is a systemd system unit that runs the agent as root
(Q62 in [design.md](../design.md)).

The runner is started in a session of its own
([ADR 0025](0025-detaching-the-runner.md)). systemd does not go by sessions
or process groups. It keeps every process of a unit in one control group,
and when the unit's main process ends, for whatever reason, it stops the
unit, which means signalling everything in that group. Measured on Ubuntu
24.04 with systemd 255
([experiment](../experiments/2026-12-systemd-unit.md)): under a unit with
default settings a restart of the unit, a stop, and a kill of the agent
alone each end every runner and every tracked command. A command that
ignores `SIGTERM` holds the restart for the stop timeout of 90 seconds.

The same experiment measured a way out. A process that systemd has moved
into a transient scope unit is in a control group of its own. It survived
all three, with the agent's unit at default settings, and the agent that
started afterwards reported the process `running`.

## Decision
On Linux, a runner that finds itself in the control group of a systemd
service asks systemd for a scope of its own before it starts the command.
The command and everything it starts are then born in that scope.

**Who asks, and when.** The runner asks, for itself, after it holds the
runner lock ([ADR 0029](0029-runner-lock-and-control-files.md)) and has read
the request, and before it starts the command. It does not start the command
until it has the answer or the wait is over. No process of the tree is ever
in the service's control group except the runner itself, for the moment
between its start and the move.

**When it asks.** Only when the last part of its own control group, as
`/proc/self/cgroup` gives it, is a unit whose name ends in `.service`. That
is the case in which systemd ends it together with the agent. A runner whose
agent was started from a terminal, a desktop session, a container without
systemd or a test asks for nothing, and nothing changes for it.

**Whom it asks.** The manager that can grant the request:
- As root, the system manager, on the system bus.
- As another user, the user manager of that user, on the bus in
  `XDG_RUNTIME_DIR`. The system manager refuses a standard user. A user
  manager exists for a user who is logged in, or for whom lingering is
  enabled (`loginctl enable-linger`, once, by root); a system unit that runs
  the agent as that user must also set `XDG_RUNTIME_DIR`. Where there is no
  such bus, the request fails and is handled as below.

**The request.** `StartTransientUnit` of `org.freedesktop.systemd1.Manager`,
which is the request `systemd-run --scope` makes for itself and the one that
container runtimes use to place a container:
- the name `remote-agent-runner-<process ID>.scope`; the process ID is
  unique, so the name is;
- `PIDs`: the runner's own process ID;
- `Description`: says that it is the runner of that process;
- `CollectMode=inactive-or-failed`, so that a scope whose processes were
  killed does not stay listed as failed.

Nothing else is set. The scope is placed where systemd places scopes by
default, and keeps systemd's defaults for how a scope is stopped.

The answer to the call names a job. The runner does not wait for the job's
signal. It reads `/proc/self/cgroup` until that names the scope, which is the
fact that matters, for at most five seconds.

**The request is sent with `github.com/godbus/dbus/v5`**, which speaks the
D-Bus protocol in Go and needs no cgo ([ADR 0011](0011-implementation-language-go.md),
[ADR 0024](0024-dependencies-and-cgo.md)). It is linked into the agent on
Linux only.

**When the request fails or the wait runs out,** the runner starts the
command all the same. A process that runs, and ends with the unit, serves a
test better than one that is refused, and REL-4 is a "should". The failure
is not silent:
- the runner writes the reason to `runner.log`;
- the `started` record of the process carries either `scope`, the name of
  the scope the runner is in, or `scope_error`, the reason it is in none.
  Both are absent when no scope was asked for. The records change by adding
  fields only;
- the agent logs a warning the first time it finds `scope_error` in a
  process it started, once for each start of the agent, as it does for a
  Windows job that a runner cannot leave (ADR 0025).

**Stopping what the agent tracks.** Stopping or restarting the agent's unit
no longer stops tracked processes. That is what REL-4 asks for. An operator
who wants them gone stops them through the API before stopping the agent, or
afterwards with systemd itself: `systemctl stop 'remote-agent-runner-*.scope'`.
Each scope is a unit that `systemctl` lists, with the process ID in its name.

**What does not change.** The runner still starts in a session of its own,
which is what separates it from a terminal and matters wherever there is no
service. The command's tree is still the process group
([ADR 0014](0014-stopping-a-process.md)): stopping, the deadline and the
leftover count work as before. The runner stays a child of the agent while
the agent lives, since a control group is not a parent.

**How it is checked.** One acceptance case runs an agent under a system unit
with default settings, starts a process, and then, for a restart of the
unit, a stop followed by a start, and a kill of the agent alone, requires
that the runner and the command still run and that the next agent reports
the process `running`. It needs root and systemd, so it runs only where an
environment variable asks for it, as one more step of the Linux jobs in CI,
the way the test that sets the clock runs on Windows.

## Alternatives considered
- **`KillMode=process` in the unit file.** Measured: runner and command
  survive. It needs no code. It is a line that whoever installs the unit
  must remember; without it the agent looks the same and loses every
  process at its next restart. The manual of systemd advises against the
  setting, and the journal gets a warning at every stop and start of the
  unit. The processes stay in the unit's control group, where systemd
  cannot tell them from a failed stop. It also leaves a successor of the
  update handover running unsupervised while systemd starts a second agent
  beside it (Q66).
- **Narrowing REL-4** to an agent that no service manager runs. Every
  restart of the unit, one for an update included, would end every tracked
  process. A runner for each process
  ([ADR 0009](0009-per-process-runner.md)) exists so that this does not
  happen.
- **`KillMode=mixed`.** Measured: everything ends, and every process is
  reported `runner_lost`.
- **The agent asks, for each runner it has started.** The agent would keep
  one connection to the bus and know at once when a request was refused.
  The runner would have to wait for something another process does before
  it may start the command, with a limit on both sides, and the agent would
  have to notice and replace a connection that the bus closed. The runner
  asking for itself needs no agreement between the two.
- **Starting the runner through `systemd-run --scope`.** The runner would be
  born in the scope. `systemd-run` reports a refused request by its exit
  code, which the agent cannot tell from a runner that failed, and the agent
  would depend on a program being installed and found.
- **Sending the request with `busctl`.** The experiment did so. It is a
  program to find and start for every process, and an error is text to
  search instead of a name.
- **`github.com/coreos/go-systemd`.** It wraps the same call and waits for
  the job. It is a second module on top of `godbus/dbus`, for one call whose
  result is read from `/proc` in any case.
- **systemd's own socket, `/run/systemd/private`,** in place of the system
  bus. Measured: it works for root and needs no bus daemon. It is an
  interface that systemd keeps for its own tools and does not promise to
  others, and a machine that runs systemd runs a bus.
- **Writing to the control group file system directly.** systemd owns that
  tree. It moves or removes what it did not create, unless the unit is
  given a subtree with `Delegate=`, which is again a line in the unit file,
  and a process in a delegated subtree is still inside the unit that
  systemd stops.
- **A slice of its own for all scopes.** It would give an operator one name
  to stop. `systemctl` accepts a pattern for unit names, which does the
  same without another unit to describe and configure.
- **A setting that switches the request off.** Nothing asks for it today. An
  operator who wants a stop of the unit to end everything can stop the
  scopes by pattern.
- **Asking whenever systemd runs the machine,** and not only inside a
  service. An agent started from a login session is not restarted by
  systemd, and the acceptance suite starts hundreds of processes from such
  a session on every Linux machine; each would ask a user manager for a
  scope for no gain.

## Consequences
- REL-4 holds under a systemd unit with default settings, for an agent that
  runs as root. Measured with the runner moved from outside, and with a
  stand-in that asks for itself; see "Measured" below. The agent's own
  request is checked by the acceptance case once it is built.
- **A stop of the agent's unit leaves tracked processes running.** Whoever
  expects `systemctl stop` to leave nothing behind has to stop the scopes
  too. The description of how the agent is installed as a service, which
  M7 writes, has to say so.
- **A shutdown stops every scope.** systemd sends `SIGTERM` to the runner
  and the command, and `SIGKILL` after the stop timeout. The runner ignores
  `SIGTERM`, so a command that ends on it is recorded as exited with code
  143, as it is today under a unit, and a command that ignores it holds the
  shutdown for up to 90 seconds. Not measured (Q72).
- **A standard user needs more than the unit file.** Lingering for that
  user and `XDG_RUNTIME_DIR` in the unit, or the request fails and the
  warning says so. The scope then lives under that user's manager and ends
  when that manager does. Measured with stand-ins; the agent as a standard
  user under a unit is for the machines of M7.
- A runner that is killed between its start and the move, because the unit
  was restarted in that moment, never started the command. The next agent
  finds an accepted process without a runner and gives it the outcome it
  gives today.
- When the wait runs out and systemd moves the runner afterwards, the
  command stays in the service's control group and the runner leaves it. A
  restart of the unit then ends the command, and the runner records how.
  The record carries `scope_error` either way.
- A client cannot tell from the API whether a process is in a scope. The
  record holds it. Showing it is a decision about the API that this record
  does not make.
- **Each start of a process under a service makes one connection to the bus
  and one request.** See "Measured" for what that costs.
- The agent on Linux links `github.com/godbus/dbus/v5`, which is added to
  the list in `acceptance/dependencies_test.go`.
- A scope is the control group that a tree could be tracked by (Q51): a
  process that leaves the process group is still in it. This record does
  not use it for that. Q51 stays open, with the right to create the group
  now answered for an agent under a service.
- Not covered, and not measured: a user unit, a desktop session (PROC-8),
  a machine with the older control group hierarchy, another version of
  systemd, and a service manager other than systemd.

## Measured
On Ubuntu 24.04 with systemd 255, on a hosted virtual machine, with a
stand-in for the runner that makes the request of this record
([experiment D](../experiments/2026-12-systemd-unit.md)):
- Under a unit with default settings, the stand-in and the command it
  started after the request survived a restart of the unit, a stop, and a
  kill of the main process. Both were in the scope.
- As root over the system bus, 20 of 20 requests worked. Connecting took
  0.9 ms (largest 1.2 ms), and the request 3.4 ms (largest 3.8 ms) until
  the process found itself in the scope.
- The system manager refuses a standard user with the error
  `org.freedesktop.DBus.Error.InteractiveAuthorizationRequired`. Without a
  user manager there is no bus to connect to. With lingering enabled and
  `XDG_RUNTIME_DIR` set in the unit, the request works, and the scope lies
  under that user's manager.
- A scope whose processes were killed was gone from the list of units.

Not measured: the runner of the agent making the request. That is what the
acceptance case of this record checks once the runner is built.
