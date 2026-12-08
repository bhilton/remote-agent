package files

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"syscall"
)

// What can be wrong with a request, besides what the operating system says.
var (
	// ErrNotAFile means the path names something that is not a regular
	// file, where one is needed.
	ErrNotAFile = errors.New("not a regular file")
	// ErrNotADirectory means the path, or a part of it that must be a
	// directory, names something else.
	ErrNotADirectory = errors.New("not a directory")
	// ErrNotEmpty means a directory was to be removed alone and holds
	// something.
	ErrNotEmpty = errors.New("the directory is not empty")
	// ErrChecksum means uploaded content does not have the checksum the
	// client gave.
	ErrChecksum = errors.New("the content does not have the expected checksum")
)

// InvalidError means the request itself is wrong, whatever is on disk.
type InvalidError struct {
	message string
}

// Error implements the error interface.
func (e *InvalidError) Error() string {
	return e.message
}

// Invalid returns an InvalidError with the given text.
func Invalid(format string, args ...any) error {
	return &InvalidError{message: fmt.Sprintf(format, args...)}
}

// Kind is the class of an error of this package, for the caller that has to
// answer a client.
type Kind int

// The classes of errors.
const (
	// KindOther is a failure that the client did not cause and cannot
	// avoid, such as a disk that is full.
	KindOther Kind = iota
	// KindInvalid: the request is wrong in itself. That includes a path with
	// a name that the file system cannot hold, whatever is on disk.
	KindInvalid
	// KindNotFound: nothing has this path.
	KindNotFound
	// KindDenied: the operating system does not let the agent's account do
	// this.
	KindDenied
	// KindNotAFile: the path names something that is not a regular file.
	KindNotAFile
	// KindNotADirectory: the path, or a part of it, is not a directory.
	KindNotADirectory
	// KindNotEmpty: the directory holds something.
	KindNotEmpty
	// KindInUse: another program has the file open in a way that forbids
	// this. Only Windows has that.
	KindInUse
	// KindChecksum: uploaded content does not have the expected checksum.
	KindChecksum
)

// KindOf returns the class of an error that a function of this package
// returned.
func KindOf(err error) Kind {
	var invalidRequest *InvalidError
	switch {
	case errors.As(err, &invalidRequest), nameRefused(err):
		return KindInvalid
	case errors.Is(err, ErrChecksum):
		return KindChecksum
	case errors.Is(err, ErrNotAFile), errors.Is(err, syscall.EISDIR):
		return KindNotAFile
	case errors.Is(err, ErrNotADirectory), fileOnTheWay(err):
		return KindNotADirectory
	case errors.Is(err, ErrNotEmpty):
		return KindNotEmpty
	case inUse(err):
		return KindInUse
	case errors.Is(err, fs.ErrNotExist):
		return KindNotFound
	case errors.Is(err, fs.ErrPermission):
		return KindDenied
	}
	return KindOther
}

// CleanPath checks a path that a client sent and returns it in its shortest
// form. A path must be absolute: the agent's working directory is not
// something a client knows or should depend on.
func CleanPath(path string) (string, error) {
	switch {
	case path == "":
		return "", Invalid("the path is empty")
	case strings.ContainsRune(path, 0):
		return "", Invalid("the path contains a zero byte")
	case !filepath.IsAbs(path):
		return "", Invalid("the path %q is not absolute", path)
	}
	return filepath.Clean(path), nil
}

// isRoot reports whether a clean path names the root of a file system.
func isRoot(path string) bool {
	return filepath.Dir(path) == path
}
