package files

import (
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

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
