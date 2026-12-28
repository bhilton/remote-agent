package runner

import (
	"fmt"
	"os/exec"
	"time"

	"github.com/bhilton/remote-agent/internal/process"
)

const (
	// controlPollInterval is how often the runner looks whether the agent
	// has asked it to stop the process. It bounds how long a stop request
	// waits before anything happens. Operating system file notifications
	// replace this when log following brings them.
	controlPollInterval = 250 * time.Millisecond
	// treePollInterval is how often the runner looks whether a process tree
	// that it is stopping has gone.
	treePollInterval = 20 * time.Millisecond
	// killWait is how long the runner waits for a process tree to go after
	// it was killed. A killed process is gone within moments, unless the
	// operating system cannot end it; the runner must not wait for that
	// without end.
	killWait = 10 * time.Second
)

// exit is how the command itself ended.
type exit struct {
	// err is what waiting for the command returned.
	err error
}

type processTree interface {
	count() int
	alive() bool
	requestStop() error
	kill() error
	close()
}

// supervise stays with a started command until it is over.
func (r *run) supervise(cmd *exec.Cmd, tree processTree) process.Event {
	exited := make(chan exit, 1)
	go func() { exited <- exit{err: cmd.Wait()} }()

	// A nil channel never fires, which is what a process without a deadline
	// needs. The deadline is measured by the runner's own clock from the
	// start of the command, so setting the system clock does not move it.
	var deadline <-chan time.Time
	if timeout := r.request.Timeout(); timeout > 0 {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		deadline = timer.C
	}
	control := time.NewTicker(controlPollInterval)
	defer control.Stop()
	for {
		select {
		case ended := <-exited:
			return r.afterExit(cmd, ended, tree)
		case <-deadline:
			return r.stop(process.StopTimeout, now(), cmd, exited, tree)
		case <-control.C:
			if r.dir.StopRequested() {
				return r.stop(process.StopClient, r.stopRequestedAt(), cmd, exited, tree)
			}
		}
	}
}

// afterExit deals with a command that ended by itself: whatever it left
// running is stopped, unless the request says to keep it (ADR 0018). The
// process is finished once that is done.
//
// From here on the runner looks neither for a stop request nor at the
// deadline, on purpose (ADR 0031). Both are about the command, which has
// ended. The leftover processes have been asked to end and are killed when
// the grace period that began at the exit is over, which is never later
// than a stop that came now would kill them, and a stop cannot shorten a
// grace period. A stop request that arrives now is reported by whoever
// reads the process, from the request itself.
func (r *run) afterExit(cmd *exec.Cmd, ended exit, tree processTree) process.Event {
	leftover := 0
	if !r.request.KeepsLeftovers() {
		leftover = r.stopLeftovers(tree)
	}
	// Wait reports an exit code other than zero as an error. That is an
	// outcome here, not a failure, and the process state holds it.
	if cmd.ProcessState == nil {
		return process.Lost(now(), "waiting for the command failed: "+ended.err.Error())
	}
	event := process.Exited(now(), exitCode(cmd.ProcessState))
	event.LeftoverStopped = leftover
	return event
}

// stopLeftovers stops the processes that are left of the tree after the
// command has exited, and returns how many there were.
func (r *run) stopLeftovers(tree processTree) int {
	leftover := tree.count()
	if leftover == 0 {
		return 0
	}
	if grace := r.request.Grace(); grace > 0 {
		r.requestStop(tree)
		if waitGone(tree, grace) {
			return leftover
		}
	}
	r.record(process.Killed(now()))
	r.kill(tree)
	return leftover
}

// stop stops the process because of reason: a graceful request to the whole
// tree first, and when the grace period has passed, a forced end of whatever
// is left (ADR 0014). A grace period of zero skips the request.
func (r *run) stop(reason string, requestedAt time.Time, cmd *exec.Cmd, exited <-chan exit, tree processTree) process.Event {
	r.record(process.Stopping(requestedAt, reason))
	waitReceived, gone := false, false
	if grace := r.request.Grace(); grace > 0 {
		r.requestStop(tree)
		waitReceived, gone = waitEnded(exited, tree, grace)
	}
	beforeForce := waitReceived
	if !gone {
		r.record(process.Killed(now()))
		// The command can exit during the journal write. Check again
		// immediately before force, even when grace was zero (ADR 0014).
		if !waitReceived {
			select {
			case <-exited:
				waitReceived, beforeForce = true, true
			default:
				if observer, ok := tree.(interface{ commandExited() bool }); ok {
					beforeForce = observer.commandExited()
				}
			}
		}
		r.kill(tree)
	}
	// Only delivery from Wait makes ProcessState safe to read. A
	// signalled Windows handle proves exit but does not synchronize Wait.
	if !waitReceived {
		waitReceived = r.collect(exited)
	}
	var code *int64
	if waitReceived && cmd.ProcessState != nil && (beforeForce || !matchesForce(cmd.ProcessState)) {
		ownCode := exitCode(cmd.ProcessState)
		code = &ownCode
	}
	return process.Stopped(now(), reason, code)
}

// collect waits for a killed command to be reported as ended, which is also
// what takes it out of the process table on Unix.
func (r *run) collect(exited <-chan exit) bool {
	timeout := time.NewTimer(killWait)
	defer timeout.Stop()
	select {
	case <-exited:
		return true
	case <-timeout.C:
		fmt.Fprintf(r.log, "runner: the command was still there %s after it was killed\n", killWait)
		return false
	}
}

// stopRequestedAt returns when the client asked for the stop. The record of
// the stop carries that time and not the later one at which the runner
// noticed the request: the process must report the same time before and
// after the runner has taken the request up.
func (r *run) stopRequestedAt() time.Time {
	if request, err := r.dir.StopRequest(); err == nil && request != nil {
		return request.Time
	}
	return now()
}

func (r *run) requestStop(tree processTree) {
	if err := tree.requestStop(); err != nil {
		fmt.Fprintf(r.log, "runner: asking the process to stop: %v\n", err)
	}
}

// kill ends what is left of the tree by force and waits until it is gone.
func (r *run) kill(tree processTree) {
	if err := tree.kill(); err != nil {
		fmt.Fprintf(r.log, "runner: killing the process tree: %v\n", err)
	}
	if !waitGone(tree, killWait) {
		fmt.Fprintf(r.log, "runner: part of the process tree was still there %s after it was killed\n", killWait)
	}
}

// waitEnded waits, for at most the given time, until the command has ended
// and nothing is left of the tree. It reports whether the command ended, and
// whether the whole tree is gone.
//
// The command counts as ended only once its exit was received here. Its
// process state is written by the goroutine that waits for it and must not
// be read before that.
func waitEnded(exited <-chan exit, tree processTree, limit time.Duration) (ended, gone bool) {
	timeout := time.NewTimer(limit)
	defer timeout.Stop()
	select {
	case <-exited:
	case <-timeout.C:
		return false, false
	}
	return true, waitGoneUntil(tree, timeout.C)
}

// waitGone waits until nothing is left of the tree, for at most the given
// time, and reports whether that happened.
func waitGone(tree processTree, limit time.Duration) bool {
	timeout := time.NewTimer(limit)
	defer timeout.Stop()
	return waitGoneUntil(tree, timeout.C)
}

func waitGoneUntil(tree processTree, timeout <-chan time.Time) bool {
	poll := time.NewTicker(treePollInterval)
	defer poll.Stop()
	for tree.alive() {
		select {
		case <-poll.C:
		case <-timeout:
			return !tree.alive()
		}
	}
	return true
}
