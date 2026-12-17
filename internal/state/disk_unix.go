//go:build unix

package state

import (
	"errors"
	"syscall"
)

// DiskFull reports whether the operating system reported a full disk.
func DiskFull(err error) bool {
	return errors.Is(err, syscall.ENOSPC)
}
