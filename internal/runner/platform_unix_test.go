//go:build unix

package runner

import (
	"os/exec"
	"syscall"
	"testing"
)

// dieAbnormally ends the process with a signal that cannot be handled.
func dieAbnormally() {
	_ = syscall.Kill(syscall.Getpid(), syscall.SIGKILL)
	select {}
}

// A command that a signal ended has no exit code of its own. It is reported
// the way a shell reports it, so that a client sees one number either way.
func TestRunReportsASignalAsAnExitCode(t *testing.T) {
	p, _ := ran(t, standIn("out:before;die"))
	requireExited(t, p, 128+int64(syscall.SIGKILL))
}

// spawn-session starts a descendant outside the original process group.
func platformStep(name, value string) (code int, handled bool) {
	if name == "spawn-session" {
		if err := spawn(value, func(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }); err != nil {
			return 98, true
		}
		return 0, true
	}
	return 0, false
}
