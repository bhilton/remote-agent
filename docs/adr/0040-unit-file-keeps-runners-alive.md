# 0040. Under a systemd service the unit file keeps runners alive

- **Status:** accepted
- **Date:** 2026-12-12

## Context
A tracked process must keep running when only the agent restarts (REL-4),
and a service is the first way the agent is started (REL-3). systemd keeps
every process of a unit in one control group and signals the whole group
when the unit stops. Measured on Ubuntu 24.04 with systemd 255
([experiment](../experiments/2026-12-systemd-unit.md)): under a unit with
default settings a restart of the unit, a stop, and a kill of the agent
alone each end every runner and every tracked command.

The same experiment measured two ways out. With `KillMode=process` in the
unit file, systemd signals the agent only, and runner and command survived
all three in every row. A process that systemd has moved into a scope of
its own survived as well.
[ADR 0036](0036-runner-scope-under-systemd.md) chose the scope, requested by
each runner over D-Bus. The review for excess
([review-2026-12-simplicity.md](../review-2026-12-simplicity.md), S17) found
that the scope costs a library in the agent, a request before every command
and separate rules for a standard user, and that what it adds over the unit
file line is something no requirement asks for.

## Decision
The project ships the unit file for the agent, and that file carries
`KillMode=process`. This is the supported way to run the agent under
systemd. M7 writes the file together with the description of how the agent
is installed as a service.

The runner makes no request to systemd. No D-Bus library is linked into the
agent, and the records of a process get no field about a scope.

The agent does not look at the unit it runs in. Under a unit without the
line it starts and serves as under any other, and a restart of that unit
ends its tracked processes.

**How it is checked.** One acceptance case installs the shipped unit file,
runs the agent under it, starts a process, and then, for a restart of the
unit, a stop followed by a start, and a kill of the agent alone, requires
that the runner and the command still run and that the next agent reports
the process `running`. It needs root and systemd, so it runs only where an
environment variable asks for it, as one more step of the Linux jobs in CI.
Because the case uses the shipped file, a unit file that loses the line
fails it.

Until that case runs against the shipped unit file, the restart experiment
and its workflow provide the repeatable measurement of REL-4 under systemd.
They use the real agent and the Go client without a D-Bus dependency.
Remove the experiment, its dependency check and the workflow when the case
runs. Keep the [measurements](../experiments/2026-12-systemd-unit.md) and
the reference to the complete source (S23).

**What would reopen this.** A real deployment that cannot use the shipped
unit file, or a decision to track the process tree on Linux by control
group (Q51), for which a scope per runner would be the group.

## Alternatives considered
- **A scope per runner, requested over D-Bus (ADR 0036).** REL-4 would also
  hold under a unit that someone wrote without the line. It needs a D-Bus
  library in an agent that runs as root, a round trip to systemd before
  every command, lingering and `XDG_RUNTIME_DIR` for a standard user, and
  two record fields. When the request fails the command starts all the
  same, so it protects a process only where the request succeeds.
- **The agent warns when its unit lacks the line.** It would have to ask
  systemd for a property of its own unit, which is again a D-Bus request or
  a program to find and run. The acceptance case guards the file the
  project ships. If units without the line turn up in use, this is the
  first thing to add.
- **`KillMode=mixed`.** Measured: everything ends, and every process is
  reported `runner_lost`.

## Consequences
- REL-4 holds under the shipped unit file, for root and for a standard user
  alike: the line needs nothing while the agent runs. Measured with the
  agent itself, in experiment A.
- **Under a unit without the line, a restart ends every tracked process,
  and nothing warns of it beforehand.** The description of the installation
  has to say what the line is for.
- **A stop of the agent's unit leaves tracked processes running.** That is
  what REL-4 asks for. An operator who wants them gone stops them through
  the API before stopping the agent.
- The manual of systemd advises against the setting, and the journal gets a
  warning at each stop and start of the unit, because processes are left in
  the unit's control group.
- Runners and commands stay in the control group of the agent's unit.
  In [one orderly Ubuntu reboot](../experiments/2026-12-ubuntu-graceful.md)
  both survived the transient unit stop and the runner recorded an exit
  during shutdown. Operator control after the unit stops remains open
  (Q72).
- A successor of the update handover is out of systemd's reach under this
  unit, and with `Restart=always` systemd starts a second agent beside it
  (measured, Q66). The prototype of M8 has to settle that; this record does
  not.
- Q51 stays open without the answer a scope would have given it.
