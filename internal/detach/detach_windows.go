//go:build windows

package detach

import (
	"errors"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// Start builds a command with newCommand and starts it with a console of its
// own and, where that is allowed, outside the starter's job object.
//
// Windows never ends a process because its parent ended. Two other things
// can still tie the started process to its starter:
//
//   - A shared console. Ctrl+C, Ctrl+Break and closing the console window
//     reach every process attached to it. CREATE_NO_WINDOW gives the started
//     process a new console that has no window, so events on the starter's
//     console do not reach it, and the console programs it starts in turn
//     inherit that console instead of opening a visible one each.
//   - A shared job object. Whatever started the starter may have put it in a
//     job that is terminated as a whole. CREATE_BREAKAWAY_FROM_JOB starts the
//     process outside the job. The job must permit that; when it does not,
//     Windows refuses to create the process at all, and the command is
//     started again without the flag. Result.SharesJob reports that case.
//
// Go passes a child only the three standard handles, so the started process
// does not hold the starter's listening socket or files.
//
// newCommand is called once for each attempt, because a Cmd cannot be
// started twice.
func Start(newCommand func() *exec.Cmd) (*exec.Cmd, Result, error) {
	cmd := newCommand()
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_BREAKAWAY_FROM_JOB,
	}
	err := cmd.Start()
	if err == nil {
		return cmd, Result{}, nil
	}
	// Access is denied when the starter's job forbids leaving it. A program
	// file that may not be executed gives the same error; the second attempt
	// then fails in the same way and its error is returned.
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return nil, Result{}, err
	}
	cmd = newCommand()
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	if err := cmd.Start(); err != nil {
		return nil, Result{}, err
	}
	return cmd, Result{SharesJob: true}, nil
}
