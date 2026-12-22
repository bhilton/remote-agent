package process

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// ProbeRunnerLock reports whether another holder owns the lock and returns
// the descriptor so callers can verify even a free lock is the original.
// The caller closes a non-nil descriptor. Probe only after publication
// or completion, when a runner cannot still be trying to take the lock.
func (d Dir) ProbeRunnerLock() (*os.File, bool, error) {
	f, err := os.OpenFile(d.lockFile(), os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, false, err
	}
	err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return f, true, nil
	}
	if err != nil {
		f.Close()
		return nil, false, err
	}
	return f, false, nil
}
