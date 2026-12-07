package files

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Types of what a path can name.
const (
	// TypeFile is a regular file.
	TypeFile = "file"
	// TypeDirectory is a directory.
	TypeDirectory = "directory"
	// TypeSymlink is a symbolic link. Only a listing reports one; Stat
	// follows links.
	TypeSymlink = "symlink"
	// TypeOther is anything else, such as a device or a socket.
	TypeOther = "other"
)

// Info describes what a path names.
type Info struct {
	// Path is the absolute path.
	Path string
	// Type is TypeFile, TypeDirectory, TypeSymlink or TypeOther.
	Type string
	// Size is the number of bytes of a regular file, and zero for
	// everything else.
	Size int64
	// ModifiedAt is when the content last changed, in UTC.
	ModifiedAt time.Time
	// Mode is the permission bits as an octal number, such as "0644". It
	// is empty on Windows, which has no such bits.
	Mode string
	// Problem says, in a listing, why the entries of this directory are
	// missing. It is empty otherwise.
	Problem string
}

func infoOf(path string, info fs.FileInfo) Info {
	described := Info{Path: path, Type: typeOf(info.Mode()), ModifiedAt: info.ModTime().UTC()}
	if described.Type == TypeFile {
		described.Size = info.Size()
	}
	if runtime.GOOS != "windows" {
		described.Mode = fmt.Sprintf("%04o", info.Mode().Perm())
	}
	return described
}

func typeOf(mode fs.FileMode) string {
	switch {
	case mode.IsRegular():
		return TypeFile
	case mode.IsDir():
		return TypeDirectory
	case mode&fs.ModeSymlink != 0:
		return TypeSymlink
	}
	return TypeOther
}

// Stat describes what path names. A symbolic link is followed, so the
// answer is about what a read of the path would read.
func Stat(path string) (Info, error) {
	info, err := os.Stat(path)
	if err != nil {
		return Info{}, err
	}
	return infoOf(path, info), nil
}

// ListOptions say what a listing holds.
type ListOptions struct {
	// Recursive also lists what is in the directories of the directory, at
	// every depth.
	Recursive bool
	// Glob, when not empty, keeps the entries whose name matches the
	// pattern. Directories are still searched when their name does not
	// match.
	Glob string
}

// Listing is an opened directory that is ready to be listed. Opening and
// listing are two steps so that a caller can answer a directory that cannot
// be listed with an error before it sends the first entry.
// checkNamePattern refuses a pattern that cannot be used on names. A pattern
// with a path separator is refused instead of matching nothing: the caller
// meant a path, and an empty listing would look like an empty directory.
func checkNamePattern(pattern string) error {
	if _, err := filepath.Match(pattern, ""); err != nil {
		return Invalid("the pattern %q is not valid", pattern)
	}
	if strings.ContainsRune(pattern, '/') || strings.ContainsRune(pattern, filepath.Separator) {
		return Invalid("the pattern %q names a path; it is matched against the names of entries", pattern)
	}
	return nil
}

type Listing struct {
	root    string
	opts    ListOptions
	entries []fs.DirEntry
}

// OpenListing reads the directory at path. The errors are those of the
// operating system, ErrNotADirectory and an InvalidError for a pattern that
// is not one.
func OpenListing(path string, opts ListOptions) (*Listing, error) {
	if err := checkNamePattern(opts.Glob); err != nil {
		return nil, err
	}
	entries, err := readDirectory(path)
	if err != nil {
		return nil, err
	}
	return &Listing{root: path, opts: opts, entries: entries}, nil
}

// readDirectory returns the entries of a directory, sorted by name.
func readDirectory(path string) ([]fs.DirEntry, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s: %w", path, ErrNotADirectory)
	}
	return os.ReadDir(path)
}

// Each calls visit for every entry, a directory before what it holds and
// the entries of one directory in the order of their names. Symbolic links
// are reported and not followed. It stops at the first error that visit
// returns and returns it.
//
// A directory further down that cannot be read is reported with a Problem
// and without its entries: one closed directory must not make a whole tree
// unlistable.
func (l *Listing) Each(visit func(Info) error) error {
	return l.each(l.root, l.entries, visit)
}

func (l *Listing) each(dir string, entries []fs.DirEntry, visit func(Info) error) error {
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		// The entry is asked by name and not through the directory. NTFS
		// may bring the size in a directory entry up to date late while a
		// file is open for writing, and a log that is being written is
		// exactly the file whose size a client wants. The hosted Windows
		// machine did not show a late size; asking by name does not depend
		// on it.
		info, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			// Removed since the directory was read.
			continue
		}
		if err != nil {
			return err
		}
		described := infoOf(path, info)
		var below []fs.DirEntry
		if l.opts.Recursive && info.IsDir() {
			if below, err = os.ReadDir(path); err != nil {
				described.Problem = err.Error()
			}
		}
		if l.matches(entry.Name()) || described.Problem != "" {
			if err := visit(described); err != nil {
				return err
			}
		}
		if err := l.each(path, below, visit); err != nil {
			return err
		}
	}
	return nil
}

func (l *Listing) matches(name string) bool {
	if l.opts.Glob == "" {
		return true
	}
	// The pattern was checked when the listing was opened.
	matched, _ := filepath.Match(l.opts.Glob, name)
	return matched
}
