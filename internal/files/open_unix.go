//go:build unix

package files

import (
	"fmt"
	"os"
	"syscall"
)

// Open opens the file at path for reading, in a way that leaves every other
// program free to write to it, rename it and remove it.
//
// On Linux and macOS every open file is like that.
func Open(path string) (*os.File, error) {
	return os.Open(path)
}

// Inspect describes an open file. It asks the operating system about the
// file itself and not about a name, so the answer is about this file even
// after it was renamed or removed.
func Inspect(file *os.File) (Held, error) {
	info, err := file.Stat()
	if err != nil {
		return Held{}, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return Held{}, fmt.Errorf("%s: the operating system gave no file identity", file.Name())
	}
	return Held{
		Identity: identityOf(stat),
		Size:     info.Size(),
		Linked:   stat.Nlink > 0,
	}, nil
}

// IdentityAt returns the identity of the file that path names now. A
// symbolic link is followed.
func IdentityAt(path string) (Identity, error) {
	info, err := os.Stat(path)
	if err != nil {
		return Identity{}, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return Identity{}, fmt.Errorf("%s: the operating system gave no file identity", path)
	}
	return identityOf(stat), nil
}

func identityOf(stat *syscall.Stat_t) Identity {
	// The conversions are needed: the types of these fields differ between
	// Linux and macOS.
	return Identity{Volume: uint64(stat.Dev), Index: uint64(stat.Ino)} //nolint:unconvert
}
