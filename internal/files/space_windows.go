package files

import (
	"strings"

	"golang.org/x/sys/windows"
)

// GetDiskFreeSpaceEx requires a trailing backslash on UNC paths.
// A cleaned drive root already has one.
func diskSpacePath(path string) string {
	if strings.HasSuffix(path, `\`) {
		return path
	}
	return path + `\`
}

func filesystemSpace(path string) (total, available uint64, err error) {
	dir, err := windows.UTF16PtrFromString(diskSpacePath(path))
	if err != nil {
		return 0, 0, err
	}
	// The last output counts all free space, ignoring the caller's quota.
	if err := windows.GetDiskFreeSpaceEx(dir, &available, &total, nil); err != nil {
		return 0, 0, err
	}
	return total, available, nil
}
