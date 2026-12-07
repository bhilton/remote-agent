package files

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/bhilton/remote-agent/internal/state"
)

// defaultFileMode is the mode of a new file that a client uploads without
// naming one.
const defaultFileMode fs.FileMode = 0o644

// OpenRegular opens the regular file at path for reading and returns it
// with its size now. The caller closes the file. A directory, a device or
// anything else that is not a regular file is refused with ErrNotAFile:
// reading one can block for ever or never end.
func OpenRegular(path string) (*os.File, int64, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() {
		return nil, 0, fmt.Errorf("%s: %w", path, ErrNotAFile)
	}
	file, err := Open(path)
	if err != nil {
		return nil, 0, err
	}
	// The size is asked of the open file. Asked of the name, it could be
	// the size of another file that has taken the name since.
	held, err := Inspect(file)
	if err != nil {
		_ = file.Close()
		return nil, 0, err
	}
	return file, held.Size, nil
}

// contextReader fails a read once its context is done, so that work on a
// large file stops when the client has gone away.
type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(buffer []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(buffer)
}

// Checksum returns the size and the SHA-256 checksum, in hexadecimal, of
// the regular file at path. It reads the whole file.
func Checksum(ctx context.Context, path string) (size int64, sum string, err error) {
	file, _, err := OpenRegular(path)
	if err != nil {
		return 0, "", err
	}
	defer file.Close()
	hash := sha256.New()
	if size, err = io.Copy(hash, contextReader{ctx: ctx, reader: file}); err != nil {
		return 0, "", err
	}
	return size, hex.EncodeToString(hash.Sum(nil)), nil
}

// WriteOptions say how an uploaded file is written.
type WriteOptions struct {
	// SHA256, when not empty, is the checksum the content must have, in
	// hexadecimal. Content with another checksum is not written.
	SHA256 string
	// Mode, when not nil, is the permission bits of the file. Without it a
	// file that is replaced keeps its bits and a new file gets 0644. It has
	// no effect on Windows.
	Mode *fs.FileMode
}

// Written describes a file that Write has written.
type Written struct {
	// Info describes the file as it is now.
	Info Info
	// SHA256 is the checksum of the content that was written.
	SHA256 string
	// Created is true when there was no file at the path before.
	Created bool
}

// Write creates the file at path with the content, or replaces it.
//
// The content goes to a file of another name in the same directory, which
// takes the name of the target only when all of it has arrived, has the
// expected checksum and is flushed to disk. A reader of the path therefore
// finds the old file or the new one, and an upload that fails leaves the
// path as it was. The directory must exist.
func Write(path string, content io.Reader, opts WriteOptions) (Written, error) {
	mode, created, err := modeFor(path, opts.Mode)
	if err != nil {
		return Written{}, err
	}
	partial, sum, err := writePartial(path, content, mode)
	if err != nil {
		return Written{}, err
	}
	if opts.SHA256 != "" && !strings.EqualFold(opts.SHA256, sum) {
		_ = os.Remove(partial)
		return Written{}, fmt.Errorf("%w: it is %s", ErrChecksum, sum)
	}
	if err := state.RenameReplacing(partial, path); err != nil {
		_ = os.Remove(partial)
		return Written{}, err
	}
	info, err := Stat(path)
	if err != nil {
		return Written{}, err
	}
	return Written{Info: info, SHA256: sum, Created: created}, nil
}

// modeFor returns the permission bits for the file that will be at path,
// and whether nothing is there yet. What is there must be a regular file.
func modeFor(path string, wanted *fs.FileMode) (mode fs.FileMode, created bool, err error) {
	existing, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		mode, created = defaultFileMode, true
	case err != nil:
		return 0, false, err
	case !existing.Mode().IsRegular():
		return 0, false, fmt.Errorf("%s: %w", path, ErrNotAFile)
	default:
		mode = existing.Mode().Perm()
	}
	if wanted != nil {
		mode = wanted.Perm()
	}
	return mode, created, nil
}

// writePartial writes the content to a new file next to path and returns
// its name and the checksum of the content. The file is complete, flushed
// and closed, and has the given mode. On an error nothing is left behind.
func writePartial(path string, content io.Reader, mode fs.FileMode) (partial, sum string, err error) {
	// The name starts with a dot and says what the file is, for whoever
	// finds one that an agent left behind when it was killed in the middle
	// of an upload.
	file, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".upload-*")
	if err != nil {
		return "", "", err
	}
	partial = file.Name()
	hash := sha256.New()
	_, err = io.Copy(io.MultiWriter(file, hash), content)
	if err == nil && runtime.GOOS != "windows" {
		err = file.Chmod(mode)
	}
	if err == nil {
		// Without this, a machine that loses power right after the rename
		// can come back with an empty file under the final name.
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(partial)
		return "", "", err
	}
	return partial, hex.EncodeToString(hash.Sum(nil)), nil
}

// MakeDirectory creates the directory at path together with every missing
// directory above it. A directory that is already there is not an error;
// created is then false.
func MakeDirectory(path string) (info Info, created bool, err error) {
	existing, err := os.Stat(path)
	switch {
	case err == nil && !existing.IsDir():
		return Info{}, false, fmt.Errorf("%s: %w", path, ErrNotADirectory)
	case err == nil:
		return infoOf(path, existing), false, nil
	case !errors.Is(err, fs.ErrNotExist):
		return Info{}, false, err
	}
	if err := os.MkdirAll(path, 0o755); err != nil {
		return Info{}, false, err
	}
	info, err = Stat(path)
	return info, true, err
}

// Remove removes what path names: a file, a symbolic link (and not what it
// points to) or an empty directory. With recursive a directory is removed
// with everything in it.
//
// The root of a file system is never removed. A client can do no more
// through this than by running a command, but an agent that removes a whole
// volume because a client built a path wrongly is not what anyone asked for.
func Remove(path string, recursive bool) error {
	if isRoot(path) {
		return Invalid("%s is the root of a file system and is not removed", path)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return os.Remove(path)
	}
	if recursive {
		return os.RemoveAll(path)
	}
	// The operating systems do not agree on the error for a directory that
	// is not empty, so it is looked at first.
	entries, err := os.ReadDir(path)
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		return fmt.Errorf("%s: %w", path, ErrNotEmpty)
	}
	return os.Remove(path)
}
