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

// fileOnTheWay reports whether err means that a part of the path that must
// be a directory is something else. Windows does not say: it answers with
// the same error as for a directory that is missing, and that is the common
// case, so such a path counts as not found.
//
// Do not test for syscall.ENOTDIR here. Go defines it on Windows as that
// very error, ERROR_PATH_NOT_FOUND, so the test would turn every missing
// directory into "not a directory".
func fileOnTheWay(error) bool {
	return false
}

// nameRefused reports whether err means that the path holds a name that the
// file system cannot hold, such as one with a reserved character.
func nameRefused(err error) bool {
	return errors.Is(err, windows.ERROR_INVALID_NAME)
}
