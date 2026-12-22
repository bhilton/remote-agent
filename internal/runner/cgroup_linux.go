//go:build linux

package runner

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	ownership "github.com/bhilton/remote-agent/internal/cgroup"
	"github.com/bhilton/remote-agent/internal/process"
	"golang.org/x/sys/unix"
)

// runInCgroup runs the process as Run does, requiring placement in a fresh
// cgroup v2 subtree at creation. A placement failure ends the start attempt.
func runInCgroup(dir process.Dir, log io.Writer) error {
	// Reconciliation relies on exclusive access. Without it we cannot
	// even publish a failure on behalf of a possibly active runner.
	unlock, err := takeLock(dir)
	if err != nil {
		return fmt.Errorf("runner: taking the runner lock: %w", err)
	}
	defer unlock()
	absent, err := dir.VerdictAbsent()
	if err != nil {
		return fmt.Errorf("runner: checking for an earlier verdict: %w", err)
	}
	return runProcess(dir, log, launchInCgroup, !absent)
}

const cgroupRoot = "/sys/fs/cgroup"

type cgroup struct {
	path     string
	identity os.FileInfo
	log      io.Writer
	reported bool
}

func launchInCgroup(cmd *exec.Cmd, dir process.Dir, log io.Writer) (processTree, error) {
	id := filepath.Base(string(dir))
	if !process.ValidID(id) {
		return nil, errors.New("invalid process ID for command cgroup")
	}
	parent, err := runnerCgroup()
	if err != nil {
		return nil, err
	}
	group := &cgroup{path: filepath.Join(parent, "command-"+id), log: log}
	// An existing group might still belong to retained children.
	if err := os.Mkdir(group.path, 0o755); err != nil {
		return nil, err
	}
	if err := group.start(cmd, dir); err != nil {
		group.close()
		return nil, err
	}
	return group, nil
}

func (g *cgroup) start(cmd *exec.Cmd, tracked process.Dir) error {
	// Remember the leaf even if opening it fails for lack of descriptors.
	identity, err := os.Lstat(g.path)
	if err != nil {
		return err
	}
	g.identity = identity
	dir, err := os.Open(g.path)
	if err != nil {
		return err
	}
	defer dir.Close()
	if err := g.checkIdentity(dir.Stat()); err != nil {
		return err
	}
	// The startup probe has no tracked process. For commands, publish
	// ownership against the same open directory used for placement.
	if tracked != "" {
		if err := ownership.Publish(tracked, dir); err != nil {
			return fmt.Errorf("publishing command cgroup ownership: %w", err)
		}
	}
	prepareTree(cmd)
	// Moving the command after Start would let it fork outside the group.
	cmd.SysProcAttr.UseCgroupFD = true
	cmd.SysProcAttr.CgroupFD = int(dir.Fd())
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("starting command in cgroup: %w", err)
	}
	return nil
}

func runnerCgroup() (string, error) {
	path, err := processCgroup(os.Getpid())
	if err != nil {
		return "", err
	}
	var stat unix.Statfs_t
	if err := unix.Statfs(path, &stat); err != nil {
		return "", fmt.Errorf("checking cgroup %s: %w", path, err)
	}
	if stat.Type != unix.CGROUP2_SUPER_MAGIC {
		return "", fmt.Errorf("%s is not a cgroup v2 directory", path)
	}
	// The mount and /proc may have different namespace roots.
	pids, err := os.ReadFile(filepath.Join(path, "cgroup.procs"))
	if err != nil {
		return "", err
	}
	self := strconv.Itoa(os.Getpid())
	for pid := range strings.FieldsSeq(string(pids)) {
		if pid == self {
			return path, nil
		}
	}
	return "", fmt.Errorf("runner is not a member of %s", path)
}

func processCgroup(pid int) (string, error) {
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
			return filepath.Join(cgroupRoot, path), nil
		}
		break
	}
	return "", errors.New("missing or unsafe unified cgroup path")
}

// members keeps the usable part of a snapshot even if another branch
// disappears. A PID may occur more than once during migration.
func (g *cgroup) members() (map[int]bool, error) {
	members := make(map[int]bool)
	var first error
	filepath.WalkDir(g.path, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && entry.IsDir() {
			var data []byte
			data, err = os.ReadFile(filepath.Join(path, "cgroup.procs"))
			for field := range strings.FieldsSeq(string(data)) {
				pid, e := strconv.Atoi(field)
				if e != nil || pid <= 0 {
					err = fmt.Errorf("invalid cgroup PID %q in %s", field, path)
					continue
				}
				members[pid] = true
			}
		}
		if first == nil {
			first = err
		}
		return nil
	})
	return members, first
}

func (g *cgroup) requestStop() error {
	members, first := g.members()
	for pid := range members {
		err := g.terminate(pid)
		if err != nil && first == nil && !errors.Is(err, unix.ESRCH) && !errors.Is(err, os.ErrNotExist) {
			first = fmt.Errorf("signaling cgroup member %d: %w", pid, err)
		}
	}
	return first
}

// A PID from cgroup.procs could already have been reused. Pin the
// recipient before checking membership and signal only through that fd.
func (g *cgroup) terminate(pid int) error {
	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	path, err := processCgroup(pid)
	if err != nil {
		return err
	}
	if path != g.path && !strings.HasPrefix(path, g.path+"/") {
		return nil
	}
	if err := g.checkIdentity(os.Lstat(g.path)); err != nil {
		return err
	}
	return unix.PidfdSendSignal(fd, unix.SIGTERM, nil, 0)
}

// A group can disappear after the last process exits and another group
// can take its name before a delayed signal or cleanup reaches it.
func (g *cgroup) checkIdentity(current os.FileInfo, err error) error {
	if err != nil {
		return err
	}
	if !os.SameFile(g.identity, current) {
		return fmt.Errorf("command cgroup %s was replaced", g.path)
	}
	return nil
}

func (g *cgroup) kill() error {
	root, err := os.OpenRoot(g.path)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := g.checkIdentity(root.Stat(".")); err != nil {
		return err
	}
	file, err := root.OpenFile("cgroup.kill", os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer file.Close()
	_, err = file.WriteString("1")
	return err
}

func (g *cgroup) populated() (bool, error) {
	data, err := os.ReadFile(filepath.Join(g.path, "cgroup.events"))
	if err != nil {
		return false, err
	}
	return ownership.Populated(data)
}

func (g *cgroup) alive() bool {
	populated, err := g.populated()
	if err == nil {
		return populated
	}
	// Polling can run throughout grace. Report the uncertainty once.
	if !g.reported {
		fmt.Fprintf(g.log, "runner: checking population of %s: %v\n", g.path, err)
		g.reported = true
	}
	return true
}

func (g *cgroup) count() int {
	if !g.alive() {
		return 0
	}
	members, err := g.members()
	if err != nil {
		fmt.Fprintf(g.log, "runner: listing cgroup members: %v\n", err)
	}
	// A fork during enumeration can leave no visible PID in the snapshot.
	// As with process groups, count one rather than skipping cleanup.
	if len(members) == 0 && g.alive() {
		fmt.Fprintf(g.log, "runner: no members found in possibly populated %s, counting one\n", g.path)
		return 1
	}
	return len(members)
}

func (g *cgroup) close() {
	if err := g.checkIdentity(os.Lstat(g.path)); err != nil {
		fmt.Fprintf(g.log, "runner: checking command cgroup: %v\n", err)
		return
	}
	// A failed start can leave no spare descriptor to read cgroup.events.
	// Try the leaf directly. The kernel refuses populated or nested groups.
	if unix.Rmdir(g.path) == nil {
		return
	}
	// Recursive removal must stay on the verified cgroup mount even when
	// an empty subtree has been replaced or overmounted.
	if err := ownership.RemoveEmpty(g.path, g.identity); err != nil {
		fmt.Fprintf(g.log, "runner: removing command cgroup: %v\n", err)
	}
}
