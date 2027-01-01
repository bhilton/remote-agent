package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/bhilton/remote-agent/internal/cgroup"
	"golang.org/x/sys/unix"
)

const forceCode = -1 // SIGKILL has no numeric exit status.

type childTree struct {
	group *os.File
	pidfd int
}

func newChildTree() (childTree, error) {
	parent, err := cgroup.ProcessPath(os.Getpid())
	if err != nil {
		return childTree{}, err
	}
	path, err := os.MkdirTemp(parent, "workload-")
	if err != nil {
		return childTree{}, err
	}
	group, err := os.Open(path)
	if err != nil {
		return childTree{}, errors.Join(err, os.Remove(path))
	}
	// Check access without firing cgroup.kill. On Ubuntu a kill of the
	// empty group also killed the first process placed there at creation.
	control, err := os.OpenFile(filepath.Join(path, "cgroup.kill"), os.O_WRONLY, 0)
	if err == nil {
		err = control.Close()
	}
	if err != nil {
		return childTree{}, errors.Join(err, group.Close(), os.Remove(path))
	}
	return childTree{group: group, pidfd: -1}, nil
}

func (tree *childTree) start(cmd *exec.Cmd) (func() (int, error), error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{UseCgroupFD: true, CgroupFD: int(tree.group.Fd()), PidFD: &tree.pidfd}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return func() (int, error) {
		if err := cmd.Wait(); err != nil {
			if _, ok := errors.AsType[*exec.ExitError](err); !ok {
				return -1, err
			}
		}
		return cmd.ProcessState.ExitCode(), nil
	}, nil
}

func (tree childTree) live() (bool, error) {
	if tree.pidfd < 0 {
		return false, errors.New("no pidfd for deadline observation")
	}
	fds := []unix.PollFd{{Fd: int32(tree.pidfd), Events: unix.POLLIN}}
	for {
		n, err := unix.Poll(fds, 0)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return false, err
		}
		if n > 0 && fds[0].Revents&unix.POLLIN == 0 {
			return false, errors.New("unavailable pidfd observation")
		}
		return n == 0, nil
	}
}

func (tree childTree) release() error {
	if tree.pidfd >= 0 {
		return unix.Close(tree.pidfd)
	}
	return nil
}

func (tree childTree) stop(_ bool) (bool, error) {
	if active, err := tree.active(); err != nil || !active {
		return !active, err
	}
	if err := cgroup.Terminate(tree.group, tree.group.Name()); err != nil {
		return false, err
	}
	return tree.drained(time.Now().Add(250 * time.Millisecond))
}

func (tree childTree) active() (bool, error) {
	data, err := os.ReadFile(filepath.Join(tree.group.Name(), "cgroup.events"))
	if err != nil {
		return true, err
	}
	return cgroup.Populated(data)
}

func (tree childTree) kill() error { return cgroup.Kill(tree.group) }

func (tree childTree) close() (err error) {
	defer func() { err = errors.Join(err, tree.group.Close()) }()
	path := tree.group.Name()
	info, err := tree.group.Stat()
	if err != nil {
		return err
	}
	// Lost exec supervisors leave nested groups. RemoveEmpty intentionally
	// keeps populated groups, so success also requires the path to be gone.
	if err := cgroup.RemoveEmpty(path, info); err != nil {
		return err
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		return errors.Join(errors.New("child cgroup removal unconfirmed"), err)
	}
	return nil
}
