//go:build unix

package files

import (
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// Resolve each relative target from the directory containing its link.
// Concatenating targets can exceed PathMax even when the kernel follows
// the chain. Cleaning .. would change its meaning after a directory link.
func missingUploadBase(name string) (string, error) {
	dirfd := unix.AT_FDCWD
	closeDir := func() {
		if dirfd != unix.AT_FDCWD {
			_ = unix.Close(dirfd)
		}
	}
	defer closeDir()

	var buf [unix.PathMax]byte
	for range 64 {
		n, err := unix.Readlinkat(dirfd, name, buf[:])
		if err == unix.ENOENT {
			return filepath.Base(name), nil
		}
		if err != nil {
			return "", &os.PathError{Op: "readlinkat", Path: name, Err: err}
		}
		if n == len(buf) {
			return "", &os.PathError{Op: "readlinkat", Path: name, Err: unix.ENAMETOOLONG}
		}
		target := string(buf[:n])
		if dir, _ := filepath.Split(name); dir != "" && !filepath.IsAbs(target) {
			// Following links requires search permission, even in directories
			// whose entries the caller cannot list.
			next, err := unix.Openat(dirfd, dir, unix.O_DIRECTORY|unix.O_CLOEXEC|searchFlag, 0)
			if err != nil {
				return "", &os.PathError{Op: "openat", Path: dir, Err: err}
			}
			closeDir()
			dirfd = next
		}
		name = target
	}
	return "", fmt.Errorf("too many symbolic links in upload path: %s", name)
}

func createUpload(dir, digit string) (*os.File, error) {
	// A valid destination may already fill the filesystem's name limit.
	if dir == "" {
		dir = "."
	}
	return os.CreateTemp(dir, "."+digit+"-upload-*")
}
