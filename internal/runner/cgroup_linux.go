//go:build linux

package runner

import (
	"errors"
	"fmt"
	"io"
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
	lock, err := takeLock(dir)
	if err != nil {
		return fmt.Errorf("runner: taking the runner lock: %w", err)
	}
	defer lock.Close()
	absent, err := dir.VerdictAbsent()
	if err != nil {
		return fmt.Errorf("runner: checking for an earlier verdict: %w", err)
	}
	return runProcess(dir, log, launchInCgroup, lock, !absent)
}

type cgroup struct {
	path     string
	identity os.FileInfo
	log      io.Writer
	reported bool
}

func launchInCgroup(cmd *exec.Cmd, r *run) (*started, error) {
	dir, log := r.dir, r.log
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
	if err := group.start(cmd, r); err != nil {
		group.close()
		return nil, err
	}
	return startedCommand(cmd, group), nil
}

func (g *cgroup) start(cmd *exec.Cmd, tracked *run) error {
	// Remember the leaf even if opening it fails for lack of descriptors.
	identity, err := os.Lstat(g.path)
	if err != nil {
		return err
	}
	g.identity = identity
	dir, err := g.open()
	if err != nil {
		return err
	}
	defer dir.Close()
	// The startup probe has no tracked process. For commands, publish
	// ownership against the same open directory used for placement.
	if tracked != nil {
		if err := ownership.Publish(tracked.dir, dir, tracked.lock, tracked.request); err != nil {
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
	path, err := ownership.ProcessPath(os.Getpid())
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

func (g *cgroup) members() (map[int]bool, error) {
	group, err := g.open()
	if err != nil {
		return nil, err
	}
	defer group.Close()
	return ownership.Members(group)
}

func (g *cgroup) requestStop() error {
	group, err := g.open()
	if err != nil {
		return err
	}
	defer group.Close()
	return ownership.Terminate(group, g.path)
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

func (g *cgroup) open() (*os.File, error) {
	group, err := os.Open(g.path)
	if err != nil {
		return nil, err
	}
	if err := g.checkIdentity(group.Stat()); err != nil {
		group.Close()
		return nil, err
	}
	return group, nil
}

func (g *cgroup) kill() error {
	group, err := g.open()
	if err != nil {
		return err
	}
	defer group.Close()
	return ownership.Kill(group)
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
