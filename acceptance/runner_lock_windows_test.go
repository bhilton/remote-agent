package acceptance

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

func probeRunnerLock(file *os.File) (free bool, err error) {
	h := windows.Handle(file.Fd())
	var offset windows.Overlapped
	err = windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &offset)
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// Windows can delay releasing a lock after its handle closes.
	return true, windows.UnlockFileEx(h, 0, 1, 0, &offset)
}
