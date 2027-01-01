package main

import (
	"os"
	"testing"

	"github.com/bhilton/remote-agent/internal/cgroup"
	"golang.org/x/sys/unix"
)

func canContainInstaller(t *testing.T) bool {
	path, err := cgroup.ProcessPath(os.Getpid())
	if err != nil {
		return false
	}
	dir, err := os.MkdirTemp(path, "check-")
	if err != nil {
		return false
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	return true
}

func watchInstaller(t *testing.T, pid int) func() bool {
	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { unix.Close(fd) })
	return func() bool {
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		// A runtime signal can interrupt even this zero-timeout observation.
		n, err := unix.Poll(fds, 0)
		for err == unix.EINTR {
			n, err = unix.Poll(fds, 0)
		}
		if err != nil {
			t.Fatal(err)
		}
		return n == 1 && fds[0].Revents&unix.POLLIN != 0
	}
}

func invalidTree(t *testing.T) childTree {
	dir, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dir.Close() })
	return childTree{group: dir, pidfd: -1}
}

func TestRemoveLostOperation(t *testing.T) {
	if !canContainInstaller(t) {
		t.Skip("requires cgroup delegation")
	}
	tree, err := newChildTree()
	if err != nil {
		t.Fatal(err)
	}
	path := tree.group.Name()
	if _, err := os.MkdirTemp(path, "orphan-"); err != nil {
		tree.close()
		t.Fatal(err)
	}
	if err := tree.close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("nested group not released: %v", err)
	}
}
