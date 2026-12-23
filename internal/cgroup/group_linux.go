package cgroup

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/bhilton/remote-agent/internal/boot"
	"golang.org/x/sys/unix"
)

const mount = "/sys/fs/cgroup"

func validParent(path string) bool {
	return filepath.Clean(path) == path && (path == mount || strings.HasPrefix(path, mount+"/"))
}

func identify(group *os.File, id string) (owner, error) {
	o := owner{Format: 1, ID: id, Parent: filepath.Dir(group.Name()), State: managed}
	if !validParent(o.Parent) || group.Name() != filepath.Join(o.Parent, "command-"+id) {
		return owner{}, errors.New("unexpected command cgroup path")
	}
	var err error
	o.Boot, err = boot.ID()
	if err != nil {
		return owner{}, err
	}
	parent, err := openParent(o.Parent)
	if err != nil {
		return owner{}, err
	}
	defer parent.Close()
	var p, g unix.Stat_t
	if err := unix.Fstat(int(parent.Fd()), &p); err != nil {
		return owner{}, err
	}
	if err := unix.Fstat(int(group.Fd()), &g); err != nil {
		return owner{}, err
	}
	o.Device, o.ParentInode, o.GroupInode = p.Dev, p.Ino, g.Ino
	if !o.valid(id) || p.Dev != g.Dev {
		return owner{}, errors.New("invalid cgroup identity")
	}
	if err := verify(parent, "command-"+id, g.Ino); err != nil {
		return owner{}, err
	}
	return o, nil
}

// openParent checks the original delegation, which can differ from the
// replacement agent's own cgroup. Never follow a symlink or submount.
func openParent(path string) (*os.File, error) {
	root, err := os.Open(mount)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	var fs unix.Statfs_t
	if err := unix.Fstatfs(int(root.Fd()), &fs); err != nil {
		return nil, err
	}
	if fs.Type != unix.CGROUP2_SUPER_MAGIC {
		return nil, errors.New("expected cgroup v2")
	}
	name, err := filepath.Rel(mount, path)
	if err != nil {
		return nil, err
	}
	return openAt(root, name, unix.O_DIRECTORY)
}

func openAt(parent *os.File, name string, flags int) (*os.File, error) {
	fd, err := unix.Openat2(int(parent.Fd()), name, &unix.OpenHow{
		Flags:   uint64(flags | unix.O_CLOEXEC | unix.O_RDONLY),
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV,
	})
	if err != nil {
		return nil, &os.PathError{Op: "openat2", Path: name, Err: err}
	}
	return os.NewFile(uintptr(fd), name), nil
}

// Removal is name based. Recheck the name immediately before unlinking it.
// The kernel also refuses to remove a populated group.
func verify(parent *os.File, name string, inode uint64) error {
	var s unix.Stat_t
	if err := unix.Fstatat(int(parent.Fd()), name, &s, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	if s.Ino != inode || s.Mode&unix.S_IFMT != unix.S_IFDIR {
		return fmt.Errorf("replaced cgroup %s", name)
	}
	return nil
}

type population uint8

const (
	populated population = iota
	empty
	removed
)

// inspect observes only when onPopulated is nil. Reconciliation also
// handles live members and attempts to remove empty groups.
func (o owner) inspect(onPopulated func(*os.File) error) (population, error) {
	parent, err := openParent(o.Parent)
	if err != nil {
		return populated, err
	}
	defer parent.Close()
	var s unix.Stat_t
	if err := unix.Fstat(int(parent.Fd()), &s); err != nil {
		return populated, err
	}
	if s.Dev != o.Device || s.Ino != o.ParentInode {
		return populated, errors.New("cgroup delegation changed")
	}
	name := "command-" + o.ID
	group, err := openAt(parent, name, unix.O_DIRECTORY)
	// Only absence beneath the verified original delegation proves removal.
	if errors.Is(err, os.ErrNotExist) {
		return removed, nil
	}
	if err != nil {
		return populated, err
	}
	defer group.Close()
	if err := unix.Fstat(int(group.Fd()), &s); err != nil {
		return populated, err
	}
	if s.Dev != o.Device || s.Ino != o.GroupInode {
		return populated, errors.New("command cgroup changed")
	}
	status, err := observe(group)
	if onPopulated == nil {
		return status, err
	}
	if err == nil && status == populated {
		return populated, onPopulated(group)
	}
	if err != nil || status != empty {
		return status, err
	}
	if err := remove(parent, group); err != nil {
		// A racing arrival or path replacement invalidates the earlier
		// observation. Only a still-empty group is a housekeeping failure.
		if err := verify(parent, name, o.GroupInode); err != nil {
			return populated, err
		}
		status, err := observe(group)
		if status == populated && err == nil {
			return populated, errors.New("command cgroup repopulated")
		}
		return status, err
	}
	return removed, nil
}

// Distinguish events I/O during removal from an inaccessible delegation.
type eventsError struct{ error }

// Unwrap preserves the underlying filesystem error for callers.
func (e eventsError) Unwrap() error { return e.error }

func observe(group *os.File) (population, error) {
	f, err := openAt(group, "cgroup.events", 0)
	if err != nil {
		return populated, eventsError{err}
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		return populated, eventsError{err}
	}
	hasMembers, err := Populated(data)
	if err != nil || hasMembers {
		return populated, err
	}
	return empty, nil
}

// Populated reports whether cgroup.events shows live members in the subtree.
func Populated(data []byte) (bool, error) {
	for line := range strings.SplitSeq(string(data), "\n") {
		switch line {
		case "populated 0":
			return false, nil
		case "populated 1":
			return true, nil
		}
	}
	return false, errors.New("missing or invalid populated field")
}

// RemoveEmpty reopens the runner's group beneath the cgroup v2 mount.
// Retained children can outlive the runner, so leave a populated group alone.
func RemoveEmpty(path string, expected os.FileInfo) error {
	parent, err := openParent(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer parent.Close()
	group, err := openAt(parent, filepath.Base(path), unix.O_DIRECTORY)
	if err != nil {
		return err
	}
	defer group.Close()
	current, err := group.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(expected, current) {
		return errors.New("command cgroup changed")
	}
	if status, err := observe(group); err != nil || status != empty {
		return err
	}
	return remove(parent, group)
}

func remove(parent, group *os.File) error {
	var s unix.Stat_t
	if err := unix.Fstat(int(group.Fd()), &s); err != nil {
		return err
	}
	entries, err := group.ReadDir(-1)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		child, err := openAt(group, entry.Name(), unix.O_DIRECTORY)
		if err != nil {
			return err
		}
		err = remove(group, child)
		child.Close()
		if err != nil {
			return err
		}
	}
	if err := verify(parent, group.Name(), s.Ino); err != nil {
		return err
	}
	return unix.Unlinkat(int(parent.Fd()), group.Name(), unix.AT_REMOVEDIR)
}
