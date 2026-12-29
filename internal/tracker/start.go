package tracker

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/bhilton/remote-agent/internal/detach"
	"github.com/bhilton/remote-agent/internal/process"
	"github.com/bhilton/remote-agent/internal/state"
)

// Start records the request and starts a runner for it. It returns as soon
// as the runner is started, which is normally before the command is.
//
// A repeat starts nothing and returns created false. Matching content
// returns the earlier process or the error reading or settling it. Different
// content gives ErrRequestIDReused even if only the request record can
// be read.
// An invalid request is refused with a *process.InvalidError.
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
	if !t.RequestIndexComplete() {
		return nil, false, ErrRequestIndexIncomplete
	}
	// Only new work needs the serving instance. A replacement can still
	// recover earlier requests, including historical ones without an ID (ADR 0053).
	if request.ExpectedInstanceID == "" {
		return nil, false, &process.InvalidError{Field: "expected_instance_id", Problem: "required for new commands"}
	}
	if request.ExpectedInstanceID != t.instanceID {
		return nil, false, ErrAgentInstanceChanged
	}
	if !t.ContainmentAvailable() {
		return nil, false, ErrContainmentUnavailable
	}
	if !t.CleanupReady() {
		return nil, false, ErrCleanupBlocked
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
	t.trackLaunch(id)
	if err := t.launch(id, dir); err != nil {
		// The request is on disk and still reserves its ID (ADR 0027).
		return nil, true, err
	}
	p, err = dir.Load()
	return p, true, err
}

// now is the time as records hold it: in UTC, in whole milliseconds.
func now() time.Time {
	return time.Now().UTC().Truncate(time.Millisecond)
}

// repeated answers a request whose request ID is already known.
func (t *Tracker) repeated(id string, request *process.Request) (*process.Process, error) {
	dir := t.store.Dir(id)
	earlier, err := dir.ReadRequest()
	if earlier == nil {
		return nil, err
	}
	// A changed identity cannot establish either a match or a conflict.
	if earlier.RequestID != request.RequestID {
		return nil, fmt.Errorf("process %s: request ID changed", id)
	}
	if earlier.Fingerprint != "" && earlier.Fingerprint != request.Fingerprint() {
		return nil, ErrRequestIDReused
	}
	if err != nil {
		return nil, err
	}
	p, err := dir.LoadFromRequest(earlier)
	if err != nil {
		return nil, err
	}
	return t.settled(p)
}

// launch starts the runner of a process whose request is on disk. A runner
// that cannot be started is an outcome of the process, not an error of the
// request: the request was accepted and recorded. The outcome is
// start_failed, because here it is certain that the command did not run:
// there was never a runner that could have started it. A runner that was
// started and is gone is another matter (verdictForLostRunner).
func (t *Tracker) launch(id string, dir process.Dir) error {
	runner, err := t.startRunner(dir)
	if err != nil {
		t.log.Error("the runner could not be started", "process_id", id, "error", err.Error())
		defer t.changes.disown(id)
		return giveVerdict(dir, process.Verdict{
			Outcome: process.OutcomeStartFailed,
			Detail:  "the runner could not be started: " + err.Error(),
		})
	}
	t.log.Info("process accepted", "process_id", id, "runner_pid", runner.Process.Pid)
	go t.reap(id, dir, runner)
	return nil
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
	reaped := time.Now()
	var loaded time.Time
	// Wake waiters first. Collection can block behind unrelated groups,
	// and withdrawal checks ownership independently before removing history.
	var err error
	defer func() {
		signal := time.Now()
		t.changes.disown(id)
		if strings.Contains(string(dir), "TestWaitingClient") {
			fmt.Fprintf(os.Stderr, "reap=%d load=%d signal=%d ", reaped.UnixMicro(), loaded.UnixMicro(), signal.UnixMicro())
		}
		t.recovery.add(id, err != nil)
	}()
	p, err := dir.Load()
	loaded = time.Now()
	if err != nil {
		t.log.Error("the records of a process cannot be read", "process_id", id, "error", err.Error())
		return
	}
	if !p.Finished() {
		verdict := verdictForLostRunner(p, howRunnerEnded(waitErr))
		t.log.Error("the runner ended without recording an outcome", "process_id", id, "detail", verdict.Detail)
		if err = giveVerdict(dir, verdict); err != nil {
			t.log.Error("the verdict on a process could not be written", "process_id", id, "error", err.Error())
		}
		return
	}
	t.log.Info("process finished", "process_id", id, "outcome", p.Outcome)
}

// howRunnerEnded says how a runner that this agent waited for ended, for
// the detail of the verdict on its process.
func howRunnerEnded(waitErr error) string {
	if waitErr != nil {
		return "the runner ended with " + waitErr.Error()
	}
	return "the runner ended with exit code 0"
}

func giveVerdict(dir process.Dir, verdict process.Verdict) error {
	verdict.Time = now()
	return dir.WriteVerdict(verdict)
}
