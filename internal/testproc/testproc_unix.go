//go:build unix

package testproc

import (
	"errors"
	"syscall"
	"time"
)

// waitGone polls, because a process that is not a child of the caller
// cannot be waited for. A child that has ended still counts as there until
// its parent has waited for it.
func waitGone(pid int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(pollInterval)
	}
}
