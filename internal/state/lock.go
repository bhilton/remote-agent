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
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, FileMode)
	if err != nil {
		return nil, err
	}
	if err := lockFile(file); err != nil {
		_ = file.Close()
		return nil, err
	}
	// Never unlink the file. A later opener could lock a different inode.
	return func() { _ = file.Close() }, nil
}
