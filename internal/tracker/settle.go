package tracker

import (
	"errors"

	"github.com/bhilton/remote-agent/internal/process"
	"github.com/bhilton/remote-agent/internal/state"
)

// pickUp deals with a process that an earlier agent left behind, when this
// agent starts. A finished process needs nothing.
func (t *Tracker) pickUp(p *process.Process) {
	if p.Finished() {
		return
	}
	after, err := t.settle(p, false)
	if err != nil {
		t.log.Error("the process could not be settled", "process_id", p.ID, "error", err.Error())
		return
	}
	if !after.Finished() {
		t.recovery.add(p.ID, true)
		t.log.Info("process picked up", "process_id", p.ID, "state", after.State)
		if t.restartedSince(after) {
			// Not possible after a real restart of the system: nothing
			// survives one. The runner is believed, because it is there.
			t.log.Warn("the boot identity has changed although the runner of a process is alive; the process is kept",
				"process_id", p.ID, "recorded_boot_id", after.BootID, "boot_id", t.bootID)
		}
	}
}

// settled returns the process as it is once it is certain that a process
// which is not finished still has its runner.
func (t *Tracker) settled(p *process.Process) (*process.Process, error) {
	if p.Finished() || t.changes.owns(p.ID) {
		return p, nil
	}
	return t.settle(p, false)
}

// settle looks whether the runner of an unfinished process is alive and
// gives the process an outcome when it is not.
//
// A living runner holds the runner lock (ADR 0029). When the agent gets the
// lock instead, there is no runner, and none can start work while the agent
// holds it. The outcome that the agent then records stands: a runner that
// was only slow to start finds the verdict and does not start the command.
// Recovery must distinguish a held lock from failures that need backoff.
// Public reads can still return the last readable state in either case.
func (t *Tracker) settle(p *process.Process, recovery bool) (*process.Process, error) {
	dir := t.store.Dir(p.ID)
	unlock, err := t.lockForSettlement(dir)
	if recovery && err != nil {
		return nil, err
	}
	if errors.Is(err, process.ErrLocked) {
		return p, nil
	}
	if err != nil {
		// The request can consume the last inode, leaving no room to
		// create runner.lock. Report the full disk so callers can retry.
		if state.DiskFull(err) {
			return nil, err
		}
		// The file system has no locks, or the lock file cannot be opened.
		// Whether the runner lives cannot be told, so the process is left
		// as it is rather than given an outcome it may not have.
		t.warnAboutLock.Do(func() {
			t.log.Warn("the runner lock of a process cannot be taken; a lost runner will not be noticed",
				"process_id", p.ID, "error", err.Error())
		})
		return p, nil
	}
	defer unlock()
	// The runner may have recorded the outcome and exited between the read
	// that led here and the lock.
	current, err := dir.Load()
	if err != nil {
		if recovery {
			return nil, err
		}
		t.log.Error("the records of a process cannot be read", "process_id", p.ID, "error", err.Error())
		return p, nil
	}
	if current.Finished() {
		return current, nil
	}
	verdict := t.verdictWithoutRunner(current)
	// A full disk can leave both journal entries missing even after the
	// command ran. Returning the unfinished process would strand waiters.
	if err := giveVerdict(dir, verdict); err != nil {
		return nil, err
	}
	t.log.Warn("a process has no runner; it gets an outcome", "process_id", p.ID,
		"outcome", verdict.Outcome, "reason", verdict.Reason, "detail", verdict.Detail)
	return dir.Load()
}

// restartedSince reports whether the system was restarted after the process
// was accepted. Without a boot identity on either side that is not known,
// and the answer is no.
func (t *Tracker) restartedSince(p *process.Process) bool {
	return p.BootID != "" && t.bootID != "" && p.BootID != t.bootID
}

// verdictWithoutRunner decides the outcome of an unfinished process that
// has no runner.
func (t *Tracker) verdictWithoutRunner(p *process.Process) process.Verdict {
	if t.restartedSince(p) {
		// Whether the command had been started cannot be told for certain:
		// the system may have gone down before the runner's record of the
		// start reached the disk.
		return process.Verdict{
			Outcome: process.OutcomeInterrupted,
			Reason:  process.InterruptReboot,
			Detail:  "the system was restarted while the process was " + p.State,
		}
	}
	return verdictForLostRunner(p, "the runner was gone")
}

// verdictForLostRunner decides the outcome of an unfinished process whose
// runner is gone while the system kept running. lost says what is known of
// how the runner went, as the start of a sentence.
//
// The outcome is interrupted whether or not a start is on record. The
// runner starts the command first and records the start second (outcome in
// internal/runner/runner.go), so a runner that is ended between the two
// leaves a process that reads as accepted and whose command ran. The
// outcome start_failed promises a client that the command did not run, and
// the agent cannot know that from a missing record: only a runner that
// tried to start the command and could not records it.
func verdictForLostRunner(p *process.Process, lost string) process.Verdict {
	detail := lost + " while the command was running; the command may have gone on without it"
	if p.State == process.StateAccepted {
		detail = lost + " before it recorded a start; the command may have run; " +
			"see runner.log in the process directory"
	}
	return process.Verdict{
		Outcome: process.OutcomeInterrupted,
		Reason:  process.InterruptRunnerLost,
		Detail:  detail,
	}
}

// finished reports whether the process has an outcome, as cheaply as the
// records allow. It is asked many times a second while a client follows the
// output of a process.
func (t *Tracker) finished(id string, dir process.Dir) (bool, error) {
	finished, err := dir.Finished()
	if err != nil || finished || t.changes.owns(id) {
		return finished, err
	}
	p, err := t.current(id)
	if err != nil {
		return false, err
	}
	return p.Finished(), nil
}
