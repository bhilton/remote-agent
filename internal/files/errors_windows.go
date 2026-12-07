package files

import (
	"errors"

	"golang.org/x/sys/windows"
)

// inUse reports whether err means that another program has the file open
// in a way that forbids the operation: it opened the file without sharing
// it for what the agent tried, or it holds a lock on part of it.
func inUse(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}
