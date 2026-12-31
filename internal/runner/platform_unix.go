//go:build unix

package runner

import (
	"os"
	"os/exec"
	"syscall"
)

// shellCommand returns the command that runs a script file with the default
// shell (ADR 0017).
func shellCommand(scriptPath, _ string) (*exec.Cmd, error) {
	return exec.Command("bash", scriptPath), nil
}

// prepareConsole has nothing to do: there is no console.
func prepareConsole() error {
	return nil
}

// exitCode returns the exit code of a command that has ended. A command that
// was ended by a signal has none; it is given 128 plus the signal number,
// which is what a shell reports for it.
func exitCode(state *os.ProcessState) int64 {
	if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return 128 + int64(status.Signal())
	}
	return int64(state.ExitCode())
}

// An ordinary exit with code 137 is distinct from death by SIGKILL.
func matchesForce(state *os.ProcessState) bool {
	status, ok := state.Sys().(syscall.WaitStatus)
	return !ok || (status.Signaled() && status.Signal() == syscall.SIGKILL)
}
