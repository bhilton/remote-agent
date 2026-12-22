//go:build unix

package acceptance

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func probeRunnerLock(file *os.File) (free bool, err error) {
	fd := int(file.Fd())
	err = unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, unix.Flock(fd, unix.LOCK_UN)
}
