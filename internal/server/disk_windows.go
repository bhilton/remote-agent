package server

import (
	"errors"
	"syscall"

	"golang.org/x/sys/windows"
)

// Windows file operations can return a native error distinct from Go's ENOSPC.
func diskFull(err error) bool {
	return errors.Is(err, syscall.ENOSPC) || errors.Is(err, windows.ERROR_DISK_FULL) ||
		errors.Is(err, windows.ERROR_HANDLE_DISK_FULL)
}
