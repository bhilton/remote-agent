//go:build unix

package detach

import (
	"os/exec"
	"syscall"
)

// Start builds a command with newCommand and starts it in a session of its
// own.
//
// A new session has no controlling terminal and is its own process group. An
// interrupt typed at the starter's terminal, the hang-up sent when that
// terminal closes, and a signal sent to the starter's process group therefore
// do not reach the started process. Unix never ends a process because its
// parent ended, so nothing more is needed to outlive the starter.
//
// newCommand is a function because the Windows implementation may have to
// start the command a second time, and a Cmd cannot be started twice.
func Start(newCommand func() *exec.Cmd) (*exec.Cmd, Result, error) {
	cmd := newCommand()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil, Result{}, err
	}
	return cmd, Result{}, nil
}
