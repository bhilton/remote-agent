package runner

import (
	"fmt"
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
	// killWait bounds the wait after requesting force because the OS
	// may fail to end the tree.
	killWait = 10 * time.Second
)

// exit is how the command itself ended.
type exit struct {
	code         int64
	matchesForce bool
	// Only a failure to obtain a status sets err.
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
func (r *run) supervise(cmd *started) process.Event {
	tree := cmd.tree
	exited := make(chan exit, 1)
	go func() { exited <- cmd.wait() }()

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
			return r.afterExit(ended, tree)
		case <-deadline:
			return r.stop(process.StopTimeout, now(), exited, tree)
		case <-control.C:
			if r.dir.StopRequested() {
				return r.stop(process.StopClient, r.stopRequestedAt(), exited, tree)
			}
		}
	}
}

// afterExit attempts cleanup unless the request keeps leftovers (ADR 0018).
// The command has ended, so neither its deadline nor a late stop changes
// the grace period that begins at exit. Readers still report a late stop
// from the request itself (ADR 0031).
func (r *run) afterExit(ended exit, tree processTree) process.Event {
	leftover := 0
	if !r.request.KeepsLeftovers() {
		leftover = r.stopLeftovers(tree)
	}
	if ended.err != nil {
		return process.Lost(now(), "waiting for the command failed: "+ended.err.Error())
	}
	event := process.Exited(now(), ended.code)
	event.LeftoverStopped = leftover
	return event
}

// stopLeftovers returns the best-effort count that triggered cleanup.
// Processes can exit on their own and force can fail (ADR 0031).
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

// stop requests a graceful end of the tree and escalates at grace expiry
// (ADR 0014). A grace period of zero skips the graceful request.
func (r *run) stop(reason string, requestedAt time.Time, exited <-chan exit, tree processTree) process.Event {
	r.record(process.Stopping(requestedAt, reason))
	var ended *exit
	gone := false
	if grace := r.request.Grace(); grace > 0 {
		r.requestStop(tree)
		ended, gone = waitEnded(exited, tree, grace)
	}
	beforeForce := ended != nil
	if !gone {
		r.record(process.Killed(now()))
		// The command can exit during the journal write. Check again
		// immediately before force, even when grace was zero (ADR 0014).
		if ended == nil {
			select {
			case result := <-exited:
				ended, beforeForce = &result, true
			default:
				if observer, ok := tree.(interface{ commandExited() bool }); ok {
					beforeForce = observer.commandExited()
				}
			}
		}
		r.kill(tree)
	}
	// A signalled Windows handle proves exit but only the waiter supplies the status.
	if ended == nil {
		ended = r.collect(exited)
	}
	var code *int64
	if ended != nil && ended.err == nil && (beforeForce || !ended.matchesForce) {
		code = &ended.code
	}
	return process.Stopped(now(), reason, code)
}

// collect waits for the command's status after requesting force.
// Waiting also reaps the command on Unix.
func (r *run) collect(exited <-chan exit) *exit {
	timeout := time.NewTimer(killWait)
	defer timeout.Stop()
	select {
	case result := <-exited:
		return &result
	case <-timeout.C:
		fmt.Fprintf(r.log, "runner: the command was still there %s after it was killed\n", killWait)
		return nil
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

// kill requests force and waits up to killWait for the tree to drain.
func (r *run) kill(tree processTree) {
	if err := tree.kill(); err != nil {
		fmt.Fprintf(r.log, "runner: killing the process tree: %v\n", err)
	}
	if !waitGone(tree, killWait) {
		fmt.Fprintf(r.log, "runner: could not confirm the process tree emptied within %s after requesting force\n", killWait)
	}
}

// waitEnded preserves the status even if the tree outlasts grace.
func waitEnded(exited <-chan exit, tree processTree, limit time.Duration) (*exit, bool) {
	timeout := time.NewTimer(limit)
	defer timeout.Stop()
	select {
	case result := <-exited:
		return &result, waitGoneUntil(tree, timeout.C)
	case <-timeout.C:
		return nil, false
	}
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
