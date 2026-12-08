//go:build unix

package files

import (
	"errors"
	"syscall"
)

// inUse reports whether err means that another program has the file open
// in a way that forbids the operation. That cannot happen here.
func inUse(error) bool {
	return false
}

// fileOnTheWay reports whether err means that a part of the path that must
// be a directory is something else.
func fileOnTheWay(err error) bool {
	return errors.Is(err, syscall.ENOTDIR)
}

// nameRefused reports whether err means that the path holds a name that the
// file system cannot hold: here, one that is too long.
func nameRefused(err error) bool {
	return errors.Is(err, syscall.ENAMETOOLONG)
}
