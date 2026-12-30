package files

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Exclusive creation protects existing links but an upload could still
// make a dangling link readable. Follow only final links to find the name
// to avoid. The OS resolves all intermediate directory components.
func missingUploadBase(path string) (string, error) {
	// Bound the walk even if the chain changes after existingFile's Stat.
	for range 64 {
		info, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			return filepath.Base(path), nil
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			return "", fmt.Errorf("upload target appeared: %s", path)
		}
		target, err := os.Readlink(path)
		if err != nil {
			return "", err
		}
		dir, _ := filepath.Split(path)
		path = uploadLinkTarget(dir, target)
	}
	return "", fmt.Errorf("too many symbolic links in upload path: %s", path)
}

func uploadLinkTarget(dir, target string) string {
	if filepath.IsAbs(target) {
		return target
	}
	if os.IsPathSeparator(target[0]) {
		return filepath.VolumeName(dir) + target
	}
	return filepath.Join(dir, target)
}

func createUpload(dir, digit string) (*os.File, error) {
	return createShortUpload(dir, digit, rand.Text)
}

// Use an uppercase 8.3 name so Windows need not generate a second name
// that could expose the upload through the destination.
func createShortUpload(dir, digit string, random func() string) (*os.File, error) {
	var err error
	for range 100 {
		name := filepath.Join(dir, digit+random()[:7]+".UPL")
		var file *os.File
		file, err = os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
		if !errors.Is(err, fs.ErrExist) {
			return file, err
		}
	}
	return nil, err
}
