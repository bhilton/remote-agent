package main

import (
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
)

func pin(pid int) (func() error, error) {
	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		return nil, err
	}
	p := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	if n, e := unix.Poll(p, 0); e != nil || n != 0 {
		unix.Close(fd)
		return nil, fmt.Errorf("not running: %d %v", n, e)
	}
	return func() error {
		defer unix.Close(fd)
		for {
			n, e := unix.Poll(p, 90000)
			if errors.Is(e, unix.EINTR) {
				continue
			}
			if e != nil || n != 1 || p[0].Revents&unix.POLLIN == 0 {
				return fmt.Errorf("wait: %d %v %v", n, p, e)
			}
			return nil
		}
	}, nil
}
