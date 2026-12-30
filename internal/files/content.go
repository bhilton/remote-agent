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

	"github.com/bhilton/remote-agent/internal/fileio"
	"github.com/bhilton/remote-agent/internal/state"
)

// defaultFileMode is the mode of a new file that a client uploads without
// naming one.
const defaultFileMode fs.FileMode = 0o644

// Directory creation uses the same permissions for mkdir and upload parents.
const directoryMode fs.FileMode = 0o755

// Open opens a file for reading without preventing its owner from rotating it.
func Open(path string) (*os.File, error) {
	return fileio.Open(path)
}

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
	// CreateParents creates missing parent directories before writing.
	CreateParents bool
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
	// Created is true if the path was missing or was a dangling link.
	Created bool
}

// Write creates the file at path with the content, or replaces what is
// there.
//
// The content goes to a file of another name in the same directory, which
// takes the name of the target only when all of it has arrived and is
// flushed to disk. A reader of the path therefore finds the old file or the
// new one. The directory must exist unless CreateParents is set. A failure
// before rename leaves the destination unchanged. Stat can fail after
// the rename has taken effect.
//
// When path is a symbolic link, the link is replaced by the new file and
// the file it led to is not touched (ADR 0032). The new file takes from the
// file the link led to what it takes from any file it replaces: its
// permission bits, and on Unix its owner and group as far as the agent's
// account may set them. A link that leads to nothing is replaced by a new
// file; a link that leads to a directory is refused with ErrNotAFile.
func Write(path string, content io.Reader, opts WriteOptions) (Written, error) {
	replaced, err := existingFile(path)
	if err != nil {
		return Written{}, err
	}
	if opts.CreateParents && replaced == nil {
		// Leave created parents in place on failure. Other uploads may
		// already be using them.
		if err := os.MkdirAll(filepath.Dir(path), directoryMode); err != nil {
			return Written{}, err
		}
	}
	partial, sum, err := writePartial(path, content, modeFor(replaced, opts.Mode), replaced)
	if err != nil {
		return Written{}, err
	}
	// A rename replaces a symbolic link itself and never follows it.
	if err := state.RenameReplacing(partial, path); err != nil {
		_ = os.Remove(partial)
		return Written{}, err
	}
	info, err := Stat(path)
	if err != nil {
		return Written{}, err
	}
	return Written{Info: info, SHA256: sum, Created: replaced == nil}, nil
}

// existingFile describes the file at path that an upload replaces, or
// returns nil when nothing is there yet. What is there must be a regular
// file.
func existingFile(path string) (fs.FileInfo, error) {
	// Stat follows a symbolic link on purpose, while the rename in Write
	// does not: the upload replaces the link, and the file the link led to
	// decides what the new file keeps, as for any replaced file (ADR 0032).
	// A link to nothing is then nothing there, and a link to a directory is
	// refused and stays. Lstat would make every link "not a file".
	existing, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case err != nil:
		return nil, err
	case !existing.Mode().IsRegular():
		return nil, fmt.Errorf("%s: %w", path, ErrNotAFile)
	}
	return existing, nil
}

// modeFor returns the permission bits for the file that an upload writes:
// those asked for, else those of the file it replaces, else the default.
func modeFor(replaced fs.FileInfo, wanted *fs.FileMode) fs.FileMode {
	switch {
	case wanted != nil:
		return wanted.Perm()
	case replaced != nil:
		return replaced.Mode().Perm()
	}
	return defaultFileMode
}

// Choose a different digit before creation so even a destination that
// looks like an upload cannot expose partial content.
func uploadDigit(base string) string {
	if strings.HasPrefix(strings.TrimLeft(base, ". "), "0") {
		return "1"
	}
	return "0"
}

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

// writePartial writes the content to a new file next to path and returns
// its name and the checksum of the content. The file is complete, flushed
// and closed, and has the given mode, and when it replaces a file, that
// file's owner and group as far as they can be kept. On an error nothing is
// left behind.
func writePartial(path string, content io.Reader, mode fs.FileMode, replaced fs.FileInfo) (partial, sum string, err error) {
	dir, base := filepath.Split(path)
	if replaced == nil {
		base, err = missingUploadBase(path)
		if err != nil {
			return "", "", err
		}
	}
	file, err := createUpload(dir, uploadDigit(base))
	if err != nil {
		return "", "", err
	}
	partial = file.Name()
	hash := sha256.New()
	_, err = io.Copy(io.MultiWriter(file, hash), content)
	if err == nil && replaced != nil {
		err = keepOwner(file, replaced)
	}
	// The mode is set after the owner: a change of owner by an account
	// that is not the administrator can clear mode bits.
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
// directory above it. Unless exclusive is set, an existing directory is
// reused and created is false.
func MakeDirectory(path string, exclusive bool) (info Info, created bool, err error) {
	if exclusive {
		// Parents may be shared by concurrent creators. Only Mkdir on the
		// final component can decide which request created it.
		if err := os.MkdirAll(filepath.Dir(path), directoryMode); err != nil {
			return Info{}, false, err
		}
		if err := os.Mkdir(path, directoryMode); err != nil {
			if errors.Is(err, fs.ErrExist) {
				return Info{}, false, fmt.Errorf("%s: %w", path, ErrAlreadyExists)
			}
			return Info{}, false, err
		}
		info, err = Stat(path)
		return info, true, err
	}

	existing, err := os.Stat(path)
	switch {
	case err == nil && !existing.IsDir():
		return Info{}, false, fmt.Errorf("%s: %w", path, ErrNotADirectory)
	case err == nil:
		return infoOf(path, existing), false, nil
	case !errors.Is(err, fs.ErrNotExist):
		return Info{}, false, err
	}
	if err := os.MkdirAll(path, directoryMode); err != nil {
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
