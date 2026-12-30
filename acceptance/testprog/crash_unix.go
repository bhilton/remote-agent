//go:build unix

package main

import "golang.org/x/sys/unix"

func crash() error {
	return unix.Kill(unix.Getpid(), unix.SIGKILL)
}
