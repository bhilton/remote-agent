//go:build windows

package detach

import (
	"errors"
	"os/exec"
	"syscall"
	"unsafe"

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
//     process outside the starter's job, and outside the jobs that one is
//     nested in, up to the first that does not permit leaving. When the
//     starter's own job does not permit it, Windows refuses to create the
//     process at all, and the command is started again without the flag.
//     Result.InJob reports whether the process ended up in any job.
//
// Go passes a child only the three standard handles, so the started process
// does not hold the starter's listening socket or files.
//
// newCommand is called once for each attempt, because a Cmd cannot be
// started twice.
func Start(newCommand func() *exec.Cmd) (*exec.Cmd, Result, error) {
	cmd, err := startWith(newCommand, windows.CREATE_NO_WINDOW|windows.CREATE_BREAKAWAY_FROM_JOB)
	// Access is denied when the starter's job forbids leaving it. A program
	// file that may not be executed gives the same error; the second attempt
	// then fails in the same way and its error is returned.
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		cmd, err = startWith(newCommand, windows.CREATE_NO_WINDOW)
	}
	if err != nil {
		return nil, Result{}, err
	}
	return cmd, Result{InJob: inAnyJob(cmd.Process.Pid)}, nil
}

func startWith(newCommand func() *exec.Cmd, creationFlags uint32) (*exec.Cmd, error) {
	cmd := newCommand()
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: creationFlags}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return cmd, nil
}

// isProcessInJob is not among the functions that golang.org/x/sys wraps.
var isProcessInJob = windows.NewLazySystemDLL("kernel32.dll").NewProc("IsProcessInJob")

// inAnyJob reports whether the process is a member of any job object. It
// reports false when that cannot be found out, because the answer is only
// used to warn.
func inAnyJob(pid int) bool {
	member, err := memberOfJob(pid, 0)
	return err == nil && member
}

// memberOfJob reports whether the process is a member of the job object. A job
// handle of zero asks about any job at all.
func memberOfJob(pid int, job windows.Handle) (bool, error) {
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false, err
	}
	defer windows.CloseHandle(process)
	var member int32
	if ok, _, err := isProcessInJob.Call(uintptr(process), uintptr(job), uintptr(unsafe.Pointer(&member))); ok == 0 {
		return false, err
	}
	return member != 0, nil
}
