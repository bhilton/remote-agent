package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/bhilton/remote-agent/internal/cgroup"
)

type childTree struct{ group *os.File }

func newChildTree() (childTree, error) {
	parent, err := cgroup.ProcessPath(os.Getpid())
	if err != nil {
		return childTree{}, err
	}
	path, err := os.MkdirTemp(parent, "prepare-")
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
	return childTree{group}, nil
}

func (tree childTree) start(cmd *exec.Cmd) (func() error, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{UseCgroupFD: true, CgroupFD: int(tree.group.Fd())}
	return cmd.Wait, cmd.Start()
}

func (tree childTree) active() (bool, error) {
	data, err := os.ReadFile(filepath.Join(tree.group.Name(), "cgroup.events"))
	if err != nil {
		return true, err
	}
	return cgroup.Populated(data)
}

func (tree childTree) kill() error { return cgroup.Kill(tree.group) }

func (tree childTree) close() error {
	return errors.Join(tree.group.Close(), os.Remove(tree.group.Name()))
}
