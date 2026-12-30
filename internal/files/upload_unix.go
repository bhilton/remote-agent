//go:build unix

package files

import (
	"os"
	"path/filepath"
)

func uploadLinkTarget(dir, target string) string {
	if filepath.IsAbs(target) {
		return target
	}
	// Split retains the separator. Join would clean .. before the kernel
	// can follow a symlink to the directory whose parent it denotes.
	return dir + target
}

func createUpload(dir, digit string) (*os.File, error) {
	// A valid destination may already fill the filesystem's name limit.
	if dir == "" {
		dir = "."
	}
	return os.CreateTemp(dir, "."+digit+"-upload-*")
}
