package process

import (
	"errors"
	"os"

	"github.com/bhilton/remote-agent/internal/state"
)

// ErrLocked means the runner lock of a process is held, which is the case
// for as long as its runner is alive.
var ErrLocked = errors.New("the runner lock is held")

// LockRunner takes the runner lock of the process and returns the function
// that gives it up. It does not wait: when the lock is held, the error is
// ErrLocked.
//
// The lock is how an agent knows whether a runner is alive (ADR 0029). The
// runner takes it before it does anything else and holds it until it exits.
// The operating system gives the lock up when the process that holds it
// ends, however it ends, and the lock cannot outlast a restart of the
// system. Unlike a process ID it cannot be mistaken for another process.
//
// An agent that gets the lock knows there is no runner, and while it holds
// the lock no runner can start work on the process.
func (d Dir) LockRunner() (unlock func(), err error) {
	file, err := d.RunnerLock(true)
	if err != nil {
		return nil, err
	}
	return func() { file.Close() }, nil
}

// RunnerLock returns the held descriptor for cgroup ownership checks.
func (d Dir) RunnerLock(create bool) (*os.File, error) {
	file, err := state.LockedFile(d.lockFile(), create)
	if errors.Is(err, state.ErrLocked) {
		return nil, ErrLocked
	}
	return file, err
}
