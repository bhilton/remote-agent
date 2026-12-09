// Command systemd measures how the agent and its runners behave when a
// systemd unit starts the agent. It is an experiment, not a test: it
// produces a report, and a row that shows processes being killed is a
// result. It fails only when a measurement was not valid, for example when
// the tracked process was not running before the unit was restarted.
//
// It exists because two decisions rest on how a service manager treats the
// processes of a unit, and neither had been measured (the review after M3,
// bets 1 and 2; Q58 and Q66 in docs/design.md):
//
//   - A runner leaves the agent's session and process group (ADR 0025). It
//     does not leave the control group that systemd put the agent in.
//   - For an update the old agent starts the new one and exits (ADR 0013).
//     systemd watches one main process of a unit.
//
// Four experiments:
//
//   - restart: a real agent runs as a system unit and tracks one command.
//     The unit is restarted, stopped and started, or its main process is
//     killed, and the report says what became of the runner and the command
//     and what the agent reports afterwards. This is repeated for each
//     KillMode, and with the runner moved into a transient scope, as a
//     stand-in for an agent that does that itself.
//   - handover: a stand-in for the agent starts a successor that takes over
//     its port and then exits, under several kinds of unit. The report says
//     whether systemd ended the successor, started another instance beside
//     it, or followed it.
//   - rights: what a unit that runs as a standard user may ask systemd for,
//     since moving a runner out of the unit's control group needs a right
//     from somewhere.
//   - selfscope: a runner that asks systemd for a scope of its own, from
//     inside the process and over D-Bus (enterScope), before it starts its
//     command. The report says whether it and its command survive a
//     restart, a stop and a kill of the agent's unit, how long the request
//     takes over the system bus and over systemd's own socket, what a
//     standard user gets on each bus, and whether systemd forgets the scope
//     once its processes are gone.
//
// Usage, as root, on a machine that can be thrown away:
//
//	systemd run -agent /path/to/remote-agent -report report.md
//
// It installs units under /run/systemd/system, creates one standard user
// for the rights and selfscope experiments and enables lingering for it,
// and removes all of that when it ends. It is made for a hosted CI machine
// (.github/workflows/systemd-experiment.yml). The results that were
// recorded are in docs/experiments.
//
// The program also plays the stand-ins itself: the agent that hands over
// ("systemd standin"), and the agent and runner of the selfscope
// experiment ("systemd selfscope"), the way the tests of internal/detach
// let the test binary play a part.
package main
