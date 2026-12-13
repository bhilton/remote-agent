// Command systemd measures whether a tracked command and its runner survive
// a restart, a stop followed by a start, or a kill of the agent alone.
// A separate session does not take the runner out of the unit's control
// group, so the experiment compares the default, process and mixed values
// of KillMode (REL-4, ADR 0040). A process ending is a result. An invalid
// measurement fails the run.
//
// Run as root on a disposable Linux machine because the experiment installs
// a temporary unit under /run/systemd/system.
//
//	systemd run -agent /path/to/remote-agent -report report.md
package main
