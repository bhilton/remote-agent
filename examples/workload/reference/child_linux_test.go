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
