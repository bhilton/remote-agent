package tracker

import (
	"fmt"
	"os"
	"os/exec"
	"time"

	"github.com/bhilton/remote-agent/internal/detach"
	"github.com/bhilton/remote-agent/internal/process"
	"github.com/bhilton/remote-agent/internal/state"
)

// Start records the request and starts a runner for it. It returns as soon
// as the runner is started, which is normally before the command is.
//
// A request that carries the request ID of an earlier one starts nothing:
// the earlier process is returned and created is false. That makes a start
// safe to repeat for a client that did not see the answer. If the content
// differs from the earlier request, the error is ErrRequestIDReused. A
// request that is not valid is refused with a *process.InvalidError.
func (t *Tracker) Start(request *process.Request) (p *process.Process, created bool, err error) {
	if err := request.Normalize(); err != nil {
		return nil, false, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if id, known := t.byRequestID[request.RequestID]; known && request.RequestID != "" {
		p, err := t.repeated(id, request)
		return p, false, err
	}
	accepted := now()
	id := t.ids.Next(accepted)
	// The process is this agent's own from before its records exist. From
	// the moment they do, anyone who reads them looks for its runner unless
	// the process is known to be on its way (settled).
	t.changes.own(id)
	dir, err := t.store.Create(id, request, accepted, t.bootID)
	if err != nil {
		t.changes.disown(id)
		return nil, false, fmt.Errorf("recording the request: %w", err)
	}
	if request.RequestID != "" {
		t.byRequestID[request.RequestID] = id
	}
	t.launch(id, dir)
	p, err = dir.Load()
	return p, true, err
}

// now is the time as records hold it: in UTC, in whole milliseconds.
func now() time.Time {
	return time.Now().UTC().Truncate(time.Millisecond)
}

// repeated answers a request whose request ID is already known.
func (t *Tracker) repeated(id string, request *process.Request) (*process.Process, error) {
	earlier, err := t.store.Load(id)
	if err != nil {
		return nil, err
	}
	if earlier.Fingerprint != request.Fingerprint() {
		return nil, ErrRequestIDReused
	}
	return earlier, nil
}

// launch starts the runner of a process whose request is on disk. A runner
// that cannot be started is an outcome of the process, not an error of the
// request: the request was accepted and recorded.
func (t *Tracker) launch(id string, dir process.Dir) {
	runner, err := t.startRunner(dir)
	if err != nil {
		t.log.Error("the runner could not be started", "process_id", id, "error", err.Error())
		t.giveVerdict(id, dir, process.Verdict{
			Outcome: process.OutcomeStartFailed,
			Detail:  "the runner could not be started: " + err.Error(),
		})
		t.changes.disown(id)
		return
	}
	t.log.Info("process accepted", "process_id", id, "runner_pid", runner.Process.Pid)
	go t.reap(id, dir, runner)
}

// startRunner starts the runner detached from the agent, so that it and the
// process it owns outlive the agent (ADR 0003, ADR 0025). The runner's own
// messages go to a file in the process directory; it has no other way to
// say what went wrong before it can write its records.
func (t *Tracker) startRunner(dir process.Dir) (*exec.Cmd, error) {
	log, err := os.OpenFile(dir.RunnerLogFile(), os.O_WRONLY|os.O_CREATE|os.O_APPEND, state.FileMode)
	if err != nil {
		return nil, err
	}
	// The runner has its own copy of the file once it runs.
	defer log.Close()
	runner, result, err := detach.Start(func() *exec.Cmd {
		cmd := t.runnerCommand(dir)
		cmd.Stderr = log
		return cmd
	})
	if err != nil {
		return nil, err
	}
	if result.InJob {
		t.warnAboutJob.Do(func() {
			t.log.Warn("the agent runs inside a Windows job object that runners cannot leave; " +
				"if whatever started the agent terminates that job, tracked processes end with it")
		})
	}
	return runner, nil
}

// reap waits for a runner this agent started. It tells waiting requests that
// the process has changed, and it gives the process an outcome when the
// runner ended without recording one.
//
// Waiting is also what removes the ended runner from the process table on
// Unix.
func (t *Tracker) reap(id string, dir process.Dir, runner *exec.Cmd) {
	waitErr := runner.Wait()
	defer t.changes.disown(id)
	p, err := dir.Load()
	if err != nil {
		t.log.Error("the records of a process cannot be read", "process_id", id, "error", err.Error())
		return
	}
	if !p.Finished() {
		verdict := verdictForLostRunner(p, waitErr)
		t.log.Error("the runner ended without recording an outcome", "process_id", id, "detail", verdict.Detail)
		t.giveVerdict(id, dir, verdict)
		return
	}
	t.log.Info("process finished", "process_id", id, "outcome", p.Outcome)
}

// verdictForLostRunner decides the outcome of a process whose runner ended
// without recording one. If the runner never recorded a start, the command
// did not run. Otherwise it ran, may still be running, and its exit status
// is not known.
func verdictForLostRunner(p *process.Process, waitErr error) process.Verdict {
	how := "with exit code 0"
	if waitErr != nil {
		how = "with " + waitErr.Error()
	}
	if p.State == process.StateAccepted {
		return process.Verdict{
			Outcome: process.OutcomeStartFailed,
			Detail:  "the runner ended " + how + " before it started the command; see runner.log in the process directory",
		}
	}
	return process.Verdict{
		Outcome: process.OutcomeInterrupted,
		Reason:  process.InterruptRunnerLost,
		Detail:  "the runner ended " + how + " while the command was running",
	}
}

func (t *Tracker) giveVerdict(id string, dir process.Dir, verdict process.Verdict) {
	verdict.Time = now()
	if err := dir.WriteVerdict(verdict); err != nil {
		t.log.Error("the verdict on a process could not be written", "process_id", id, "error", err.Error())
	}
}
