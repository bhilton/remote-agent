package state

import (
	"errors"
	"os"
)

// ErrLocked means another open handle holds the lock.
var ErrLocked = errors.New("file is locked")

// Lock takes an exclusive lock without waiting. Keep the returned function
// reachable until release. Go opens the file without inheritance, so a
// runner cannot keep an agent's lock or a command its runner's lock.
func Lock(path string) (unlock func(), err error) {
	file, err := LockedFile(path, true)
	if err != nil {
		return nil, err
	}
	return func() { _ = file.Close() }, nil
}

// LockedFile returns the locked descriptor so its identity can be verified.
// Recovery must not recreate a missing lock and mistake it for the original.
func LockedFile(path string, create bool) (*os.File, error) {
	flags := os.O_RDWR
	if create {
		flags |= os.O_CREATE
	}
	file, err := os.OpenFile(path, flags, FileMode)
	if err != nil {
		return nil, err
	}
	if err := lockFile(file); err != nil {
		_ = file.Close()
		return nil, err
	}
	// Never unlink the file. A later opener could lock a different inode.
	return file, nil
}
