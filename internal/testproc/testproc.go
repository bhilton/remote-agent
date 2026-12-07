// Package testproc is test support for packages whose tests start real
// processes. Nothing that ships imports it.
package testproc

import "time"

// pollInterval is how often a process is looked at where the operating
// system offers nothing to wait on.
const pollInterval = 10 * time.Millisecond

// WaitGone reports whether the process with the given ID ended within the
// timeout. The process does not have to be a child of the caller.
//
// A test that leaves a process behind must wait for it this way before it
// returns. On Windows a running program keeps its binary and its working
// files in use, so the test binary and the temporary directory could not be
// removed. Elsewhere the process would linger unnoticed.
func WaitGone(pid int, timeout time.Duration) bool {
	return waitGone(pid, timeout)
}
