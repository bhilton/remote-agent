package tracker

import (
	"errors"
	"fmt"
	"time"

	"github.com/bhilton/remote-agent/internal/process"
)

// ErrNotFinished means a process cannot be removed because it has not
// finished.
var ErrNotFinished = errors.New("the process has not finished")

const (
	// runnerExitWait is how long a removal waits for a runner that has
	// recorded the outcome and is on its way out.
	runnerExitWait = 5 * time.Second
	// runnerExitPause is the pause between two looks at the runner lock.
	runnerExitPause = 20 * time.Millisecond
)

// Stop asks the runner of the process to stop it and returns the process as
// it is right after: normally still running, with the stop on record. The
// runner then carries the stop out (ADR 0014), and a caller learns of the
// end by waiting for the process.
//
// asked is false when the process had already finished, in which case
// nothing was asked of it and it is returned as it is. A process that
// finishes between the request and the answer was still asked. The error is
// process.ErrNotFound for an unknown ID.
func (t *Tracker) Stop(id string) (p *process.Process, asked bool, err error) {
	p, err = t.current(id)
	if err != nil || p.Finished() {
		return p, false, err
	}
	if err := t.requestStop(id); err != nil {
		return nil, false, fmt.Errorf("recording the stop request: %w", err)
	}
	t.log.Info("stop requested", "process_id", id)
	p, err = t.current(id)
	return p, err == nil, err
}

// requestStop writes the request to stop the process, unless one is there.
//
// The first request stands (ADR 0029): its time is the one every answer and
// the finished process report. Looking for a request and writing one are
// two steps on disk, so they are one step under a lock here. Without it two
// requests at the same moment both find none and both write, and the later
// one replaces the earlier under a runner that may have read it already.
// The agent is the only writer of this file.
func (t *Tracker) requestStop(id string) error {
	t.stopMu.Lock()
	defer t.stopMu.Unlock()
	return t.store.Dir(id).RequestStop(now())
}

// Delete removes the records and the captured output of a finished process.
// Startup protections take precedence over errors loading the records.
func (t *Tracker) Delete(id string) error {
	if t.protected[id] {
		return ErrProcessRecordUnresolved
	}
	p, err := t.current(id)
	if err != nil {
		return err
	}
	if !p.Finished() {
		return ErrNotFinished
	}
	return t.remove(p)
}

// remove removes a finished process.
//
// The process is removed once its directory is out of the store. Removing
// the directory itself comes after that and may fail, for example because
// a program still has a file in it open. That failure is no failure of the
// removal: no reader finds the process any more, and what is left is
// removed with a later check of the age limit. It used to be reported as
// one, and to skip freeing the request ID.
func (t *Tracker) remove(p *process.Process) error {
	t.awaitReap(p.ID)
	// The runner exits right after it has recorded the outcome. Until then
	// it has files in the directory open, which on Windows keeps the
	// directory from being removed.
	t.awaitRunnerExit(t.store.Dir(p.ID))
	withdrawn, err := t.withdraw(p)
	if err != nil {
		return err
	}
	t.log.Info("process removed", "process_id", p.ID)
	if err := withdrawn.Remove(); err != nil {
		t.log.Warn("what is left of a removed process cannot be removed yet",
			"process_id", p.ID, "error", err.Error())
	}
	return nil
}

// withdraw takes the process out of the store and frees its request ID
// (ADR 0027).
//
// Both happen under the lock that a start request holds while it looks up a
// request ID. A start request therefore finds the request ID with its
// process or free. Were the request ID freed in a later step, a start
// request in between would find it taken by a process that is gone, and be
// answered "not found".
func (t *Tracker) withdraw(p *process.Process) (process.Withdrawn, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	// The bounded wait is best effort. Pending ownership requires proof
	// under the actual lock before withdrawal frees the request ID.
	unlock, err := t.guardWithdrawal(p.ID)
	if err != nil {
		return "", err
	}
	defer unlock()
	withdrawn, err := t.store.Withdraw(p.ID)
	if err != nil {
		return "", err
	}
	if p.RequestID != "" && t.byRequestID[p.RequestID] == p.ID {
		delete(t.byRequestID, p.RequestID)
	}
	return withdrawn, nil
}

// awaitReap waits a short time until this agent is done with the runner it
// started for the process.
//
// The outcome is on record before the runner has exited, and the agent reads
// the records once more when it has (reap). That read must not meet a
// directory that is going or gone: it would report records that cannot be
// read, or find no outcome, take the runner for lost and write a verdict
// into what is being removed.
func (t *Tracker) awaitReap(id string) {
	deadline := time.NewTimer(runnerExitWait)
	defer deadline.Stop()
	select {
	case <-t.changes.disowned(id):
	case <-deadline.C:
	}
}

// awaitRunnerExit waits a short time until the runner lock is free. When it
// does not become free, or cannot be asked, the removal is tried anyway and
// says what stopped it.
func (t *Tracker) awaitRunnerExit(dir process.Dir) {
	deadline := time.Now().Add(runnerExitWait)
	for {
		unlock, err := t.lockForSettlement(dir)
		if err == nil {
			unlock()
			return
		}
		if !errors.Is(err, process.ErrLocked) || time.Now().After(deadline) {
			return
		}
		time.Sleep(runnerExitPause)
	}
}

// RemoveExpired removes every process that finished longer ago than the age
// limit (OPS-6), and finishes removals that were cut short. Age is measured
// by the system clock at now against the time in the record.
func (t *Tracker) RemoveExpired(now time.Time) {
	t.store.RemoveLeftovers(func(name string, err error) {
		t.log.Warn("what is left of a removed process cannot be removed", "directory", name, "error", err.Error())
	})
	if t.maxAge <= 0 {
		return
	}
	all, err := t.store.All(t.reportUnreadable)
	if err != nil {
		t.log.Error("the process records cannot be listed", "error", err.Error())
		return
	}
	for _, p := range all {
		if t.protected[p.ID] || !p.Finished() || now.Sub(p.FinishedAt) <= t.maxAge {
			continue
		}
		if err := t.remove(p); err != nil && !errors.Is(err, process.ErrNotFound) {
			t.log.Warn("a process past the age limit cannot be removed", "process_id", p.ID, "error", err.Error())
		}
	}
}
