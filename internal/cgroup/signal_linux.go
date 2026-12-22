package cgroup

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// ProcessPath reads the unified cgroup path of pid under the cgroup mount.
func ProcessPath(pid int) (string, error) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", pid))
	if err != nil {
		return "", err
	}
	return unifiedPath(string(data))
}

func unifiedPath(data string) (string, error) {
	for line := range strings.SplitSeq(data, "\n") {
		path, ok := strings.CutPrefix(line, "0::")
		if !ok {
			continue
		}
		// A path outside the namespace can begin with /../. Joining first
		// would silently resolve it to a different group.
		if path == "/" || (strings.HasPrefix(path, "/") && fs.ValidPath(path[1:]) && path != "/.") {
			return filepath.Join(mount, path), nil
		}
		break
	}
	return "", errors.New("missing or unsafe unified cgroup path")
}

// Members returns a snapshot of the PIDs in the open group and its descendants.
// A PID may appear more than once during migration.
func Members(group *os.File) (map[int]bool, error) {
	members := make(map[int]bool)
	return members, listMembers(group, members)
}

func listMembers(group *os.File, members map[int]bool) error {
	first := readMembers(group, members)
	// Keep the usable part of the snapshot even if another branch disappears.
	entries, err := group.ReadDir(-1)
	if err != nil && first == nil {
		first = err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		child, err := openAt(group, entry.Name(), unix.O_DIRECTORY)
		if err == nil {
			err = listMembers(child, members)
			child.Close()
		}
		if first == nil {
			first = err
		}
	}
	return first
}

func readMembers(group *os.File, members map[int]bool) error {
	f, err := openAt(group, "cgroup.procs", 0)
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	for field := range strings.FieldsSeq(string(data)) {
		pid, e := strconv.Atoi(field)
		if e != nil || pid <= 0 {
			err = fmt.Errorf("invalid cgroup PID %q in %s", field, group.Name())
			continue
		}
		members[pid] = true
	}
	return err
}

// Terminate sends SIGTERM to the members of the verified command group.
func Terminate(group *os.File, path string) error {
	identity, err := group.Stat()
	if err != nil {
		return err
	}
	members, first := Members(group)
	for pid := range members {
		err := TerminateMember(pid, path, identity)
		if err != nil && first == nil && !errors.Is(err, unix.ESRCH) && !errors.Is(err, os.ErrNotExist) {
			first = fmt.Errorf("signaling cgroup member %d: %w", pid, err)
		}
	}
	return first
}

// TerminateMember signals pid only if it still belongs to the original group.
// Pin the recipient before checking membership to protect against PID reuse.
func TerminateMember(pid int, root string, identity os.FileInfo) error {
	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	path, err := ProcessPath(pid)
	if err != nil {
		return err
	}
	if path != root && !strings.HasPrefix(path, root+"/") {
		return nil
	}
	current, err := os.Lstat(root)
	if err != nil {
		return err
	}
	if !os.SameFile(identity, current) {
		return fmt.Errorf("command cgroup %s was replaced", root)
	}
	return unix.PidfdSendSignal(fd, unix.SIGTERM, nil, 0)
}

// Kill forces termination in the verified subtree. A successful write does
// not prove drain, which must be observed separately.
func Kill(group *os.File) error {
	file, err := openAt(group, "cgroup.kill", unix.O_WRONLY)
	if err != nil {
		return err
	}
	defer file.Close()
	_, err = file.WriteString("1")
	return err
}
