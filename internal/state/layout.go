// Package state knows where things are in the state location (ADR 0010) and
// writes the small files the agent keeps there.
//
//	<state location>/
//	  agent/
//	    agent.lock    exclusive ownership of this state location
//	    listen.json   address, process ID and start time of the serving agent
//	    log/          the agent's own log
//	  processes/      one directory per tracked process (package process)
package state

import "path/filepath"

// Modes for what the agent creates in the state location. The group can read,
// so that another account on the machine may collect logs. The agent itself
// does not depend on these permissions: the state location can be on a file
// system that has none (ADR 0010).
const (
	// DirMode is the mode of every directory created in the state location.
	DirMode = 0o750
	// FileMode is the mode of every file created in the state location.
	FileMode = 0o640
)

// Layout gives the paths inside one state location.
type Layout struct {
	root string
}

// NewLayout returns the layout of the state location at root.
func NewLayout(root string) Layout {
	return Layout{root: root}
}

// AgentDir is the directory for the agent's own files.
func (l Layout) AgentDir() string {
	return filepath.Join(l.root, "agent")
}

// LogDir is the directory of the agent's own log (ADR 0020).
func (l Layout) LogDir() string {
	return filepath.Join(l.AgentDir(), "log")
}

// ListenFile is the file that tells where the agent is serving (ADR 0022).
func (l Layout) ListenFile() string {
	return filepath.Join(l.AgentDir(), "listen.json")
}

// ProcessesDir is the directory that holds one directory per tracked process.
func (l Layout) ProcessesDir() string {
	return filepath.Join(l.root, "processes")
}

// AgentLock is the file locked by the serving agent (ADR 0049).
func (l Layout) AgentLock() string {
	return filepath.Join(l.AgentDir(), "agent.lock")
}
