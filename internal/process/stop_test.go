package process

import (
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"
)

var (
	stopAt = acceptedAt.Add(time.Second)
	killAt = acceptedAt.Add(2 * time.Second)
)

func code(n int64) *int64 { return &n }

// A process reports the deadline, the grace period and what happens to
// leftover processes as they apply to it, the defaults included.
func TestLoadReportsHowAProcessIsStopped(t *testing.T) {
	_, dir := created(t, Request{Argv: []string{"prog"}})
	p := load(t, dir)
	if p.TimeoutSeconds != 0 || p.GraceSeconds != DefaultGraceSeconds || p.LeftoverChildren != LeftoverStop || p.Stop != nil {
		t.Errorf("with nothing asked for: %+v", p)
	}

	_, dir = created(t, Request{Argv: []string{"prog"}, TimeoutSeconds: 90, GraceSeconds: seconds(0), LeftoverChildren: LeftoverKeep})
	p = load(t, dir)
	if p.TimeoutSeconds != 90 || p.GraceSeconds != 0 || p.LeftoverChildren != LeftoverKeep {
		t.Errorf("with everything asked for: %+v", p)
	}
	request, err := dir.ReadRequest()
	if err != nil {
		t.Fatal(err)
	}
	if request.Timeout() != 90*time.Second || request.Grace() != 0 || !request.KeepsLeftovers() {
		t.Errorf("the runner reads a deadline of %s, a grace period of %s, keeps leftovers: %v",
			request.Timeout(), request.Grace(), request.KeepsLeftovers())
	}
}

// A request record that an earlier version wrote has none of the fields. It
// means what the defaults mean, for the agent and for a runner that reads
// it.
func TestRequestRecordWithoutTheLaterFields(t *testing.T) {
	_, dir := created(t, Request{Argv: []string{"prog"}})
	var record map[string]any
	data, err := os.ReadFile(dir.requestFile())
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatal(err)
	}
	for _, later := range []string{"boot_id", "timeout_seconds", "grace_seconds", "leftover_children"} {
		delete(record, later)
	}
	if data, err = json.Marshal(record); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir.requestFile(), data, 0o600); err != nil {
		t.Fatal(err)
	}

	p := load(t, dir)
	if p.TimeoutSeconds != 0 || p.GraceSeconds != DefaultGraceSeconds || p.LeftoverChildren != LeftoverStop || p.BootID != "" {
		t.Errorf("got %+v, want the defaults", p)
	}
	request, err := dir.ReadRequest()
	if err != nil {
		t.Fatal(err)
	}
	if request.Timeout() != 0 || request.Grace() != DefaultGraceSeconds*time.Second || request.KeepsLeftovers() {
		t.Errorf("the runner reads a deadline of %s, a grace period of %s, keeps leftovers: %v",
			request.Timeout(), request.Grace(), request.KeepsLeftovers())
	}
}

// The stop of a process is on record from the moment it is asked for, with
// the time of the first request, before and after the runner takes it up.
func TestStopRequest(t *testing.T) {
	_, dir := created(t, Request{Argv: []string{"prog"}})
	appendEvents(t, dir, Started(startedAt, 4312, 4300))
	if dir.StopRequested() {
		t.Fatal("a stop is asked for before anybody asked")
	}
	if request, err := dir.StopRequest(); err != nil || request != nil {
		t.Fatalf("StopRequest = %+v, %v before anybody asked", request, err)
	}

	if err := dir.RequestStop(stopAt); err != nil {
		t.Fatal(err)
	}
	// The first request stands.
	if err := dir.RequestStop(stopAt.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if !dir.StopRequested() {
		t.Error("the runner does not see the request")
	}
	p := load(t, dir)
	want := Stop{Reason: StopClient, RequestedAt: stopAt}
	if p.State != StateRunning || p.Stop == nil || *p.Stop != want {
		t.Errorf("after the request: state %s, stop %+v; want running with %+v", p.State, p.Stop, want)
	}

	appendEvents(t, dir, Stopping(stopAt, StopClient))
	if p = load(t, dir); p.Finished() || p.Stop == nil || *p.Stop != want {
		t.Errorf("while the runner stops the process: finished %v, stop %+v; want %+v", p.Finished(), p.Stop, want)
	}
}

// How a stop went is read from what the runner recorded on the way.
func TestLoadFollowsAStop(t *testing.T) {
	cases := map[string]struct {
		events   []Event
		outcome  string
		exitCode *int64
		stop     *Stop
	}{
		"ended when asked": {
			[]Event{Stopping(stopAt, StopClient), Stopped(finishedAt, StopClient, code(21))},
			OutcomeStopped, code(21), &Stop{Reason: StopClient, RequestedAt: stopAt},
		},
		"ended by force": {
			[]Event{Stopping(stopAt, StopClient), Killed(killAt), Stopped(finishedAt, StopClient, nil)},
			OutcomeStopped, nil, &Stop{Reason: StopClient, RequestedAt: stopAt, Forced: true},
		},
		"command ended, the rest by force": {
			[]Event{Stopping(stopAt, StopClient), Killed(killAt), Stopped(finishedAt, StopClient, code(21))},
			OutcomeStopped, code(21), &Stop{Reason: StopClient, RequestedAt: stopAt, Forced: true},
		},
		"past its deadline": {
			[]Event{Stopping(stopAt, StopTimeout), Stopped(finishedAt, StopTimeout, code(0))},
			OutcomeTimedOut, code(0), &Stop{Reason: StopTimeout, RequestedAt: stopAt},
		},
		"past its deadline, by force": {
			[]Event{Stopping(stopAt, StopTimeout), Killed(killAt), Stopped(finishedAt, StopTimeout, nil)},
			OutcomeTimedOut, nil, &Stop{Reason: StopTimeout, RequestedAt: stopAt, Forced: true},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, dir := created(t, Request{Argv: []string{"prog"}})
			appendEvents(t, dir, append([]Event{Started(startedAt, 4312, 4300)}, tc.events...)...)
			p := load(t, dir)
			if p.State != StateFinished || p.Outcome != tc.outcome || !p.FinishedAt.Equal(finishedAt) {
				t.Errorf("got state %s, outcome %q, finished at %s; want %q at %s", p.State, p.Outcome, p.FinishedAt, tc.outcome, finishedAt)
			}
			if (p.ExitCode == nil) != (tc.exitCode == nil) || (p.ExitCode != nil && *p.ExitCode != *tc.exitCode) {
				t.Errorf("exit code %v, want %v", p.ExitCode, tc.exitCode)
			}
			if p.Stop == nil || *p.Stop != *tc.stop {
				t.Errorf("stop %+v, want %+v", p.Stop, tc.stop)
			}
		})
	}
}

// A stop that was asked for before the command was started ends the process
// without a start.
func TestLoadFollowsAStopBeforeTheStart(t *testing.T) {
	_, dir := created(t, Request{Argv: []string{"prog"}})
	appendEvents(t, dir, Stopping(stopAt, StopClient), Stopped(finishedAt, StopClient, nil))
	p := load(t, dir)
	if p.Outcome != OutcomeStopped || p.PID != 0 || !p.StartedAt.IsZero() || p.ExitCode != nil {
		t.Errorf("got %+v, want stopped and never started", p)
	}
}

// Leftover processes that were stopped are counted in the record of the
// end. Stopping them is no stop of the process: it had already ended.
func TestLoadCountsStoppedLeftovers(t *testing.T) {
	_, dir := created(t, Request{Argv: []string{"prog"}})
	exited := Exited(finishedAt, 4)
	exited.LeftoverStopped = 2
	appendEvents(t, dir, Started(startedAt, 4312, 4300), Killed(killAt), exited)
	p := load(t, dir)
	if p.Outcome != OutcomeExited || p.ExitCode == nil || *p.ExitCode != 4 || p.LeftoverStopped != 2 || p.Stop != nil {
		t.Errorf("got outcome %q, exit code %v, %d leftovers stopped, stop %+v; want exited with 4, two stopped and no stop",
			p.Outcome, p.ExitCode, p.LeftoverStopped, p.Stop)
	}
}

// A stop request can come too late to end anything: the command had exited
// by itself, or the runner was gone. The request was answered with the stop
// on record, and the finished process keeps it. The outcome is what says
// how the process ended (ADR 0031).
func TestLoadKeepsAStopRequestThatEndedNothing(t *testing.T) {
	withLeftovers := Exited(finishedAt, 4)
	withLeftovers.LeftoverStopped = 1
	cases := map[string]struct {
		events  []Event
		verdict *Verdict
		outcome string
		stop    Stop
	}{
		"the command had exited": {
			events:  []Event{Exited(finishedAt, 4)},
			outcome: OutcomeExited,
			stop:    Stop{Reason: StopClient, RequestedAt: stopAt},
		},
		// The runner does not take a request up while it stops leftover
		// processes, so the request is all that tells of the stop.
		"leftover processes were ended by force": {
			events:  []Event{Killed(killAt), withLeftovers},
			outcome: OutcomeExited,
			stop:    Stop{Reason: StopClient, RequestedAt: stopAt, Forced: true},
		},
		"the runner was lost": {
			verdict: &Verdict{Time: finishedAt, Outcome: OutcomeInterrupted, Reason: InterruptRunnerLost},
			outcome: OutcomeInterrupted,
			stop:    Stop{Reason: StopClient, RequestedAt: stopAt},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, dir := created(t, Request{Argv: []string{"prog"}})
			appendEvents(t, dir, append([]Event{Started(startedAt, 4312, 4300)}, tc.events...)...)
			if err := dir.RequestStop(stopAt); err != nil {
				t.Fatal(err)
			}
			if tc.verdict != nil {
				if err := dir.WriteVerdict(*tc.verdict); err != nil {
					t.Fatal(err)
				}
			}
			p := load(t, dir)
			if p.State != StateFinished || p.Outcome != tc.outcome {
				t.Errorf("got state %s with outcome %q, want finished as %q", p.State, p.Outcome, tc.outcome)
			}
			if p.Stop == nil || *p.Stop != tc.stop {
				t.Errorf("stop %+v, want %+v", p.Stop, tc.stop)
			}
		})
	}
}

// A process has one stop. When the deadline passed first, a request from a
// client that came afterwards does not replace it.
func TestLoadReportsTheStopThatTheRunnerTookUp(t *testing.T) {
	_, dir := created(t, Request{Argv: []string{"prog"}, TimeoutSeconds: 1})
	appendEvents(t, dir, Started(startedAt, 4312, 4300), Stopping(stopAt, StopTimeout))
	if err := dir.RequestStop(killAt); err != nil {
		t.Fatal(err)
	}
	want := Stop{Reason: StopTimeout, RequestedAt: stopAt}
	if p := load(t, dir); p.Stop == nil || *p.Stop != want {
		t.Errorf("while the process is being stopped: stop %+v, want %+v", p.Stop, want)
	}
	appendEvents(t, dir, Stopped(finishedAt, StopTimeout, code(0)))
	if p := load(t, dir); p.Outcome != OutcomeTimedOut || p.Stop == nil || *p.Stop != want {
		t.Errorf("after the end: outcome %q with stop %+v, want timed out with %+v", p.Outcome, p.Stop, want)
	}
}

// A verdict says why the agent gave the outcome, for a client to read.
func TestVerdictReason(t *testing.T) {
	_, dir := created(t, Request{Argv: []string{"prog"}})
	if dir.HasVerdict() {
		t.Fatal("a new process has a verdict")
	}
	if err := dir.RequestStop(stopAt); err != nil {
		t.Fatal(err)
	}
	verdict := Verdict{Time: finishedAt, Outcome: OutcomeInterrupted, Reason: InterruptReboot, Detail: "the system was restarted"}
	if err := dir.WriteVerdict(verdict); err != nil {
		t.Fatal(err)
	}
	p := load(t, dir)
	if p.Outcome != OutcomeInterrupted || p.InterruptReason != InterruptReboot || !dir.HasVerdict() {
		t.Errorf("got outcome %q for the reason %q, HasVerdict %v", p.Outcome, p.InterruptReason, dir.HasVerdict())
	}
	// The stop was asked for, and the process says so. The outcome says that
	// it is not what ended the process.
	if want := (Stop{Reason: StopClient, RequestedAt: stopAt}); p.Stop == nil || *p.Stop != want {
		t.Errorf("the interrupted process reports the stop %+v, want %+v", p.Stop, want)
	}
}

// The runner lock is held by one holder at a time and is free again once
// that holder gives it up.
func TestRunnerLock(t *testing.T) {
	_, dir := created(t, Request{Argv: []string{"prog"}})
	unlock, err := dir.LockRunner()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dir.LockRunner(); !errors.Is(err, ErrLocked) {
		t.Errorf("a second holder got %v, want ErrLocked", err)
	}
	unlock()
	again, err := dir.LockRunner()
	if err != nil {
		t.Fatalf("after the lock was given up: %v", err)
	}
	again()
}

// The lock of a process that does not exist cannot be taken, and trying
// must not create its directory.
func TestRunnerLockOfNoProcess(t *testing.T) {
	store, _ := created(t, Request{Argv: []string{"prog"}})
	other := store.Dir("01ARYZ6S410000000000000001")
	if _, err := other.LockRunner(); err == nil || errors.Is(err, ErrLocked) {
		t.Errorf("LockRunner = %v, want an error that is not ErrLocked", err)
	}
	if _, err := os.Stat(string(other)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the attempt left something at %s: %v", other, err)
	}
}

func TestRemove(t *testing.T) {
	store, dir := created(t, Request{Script: "echo"})
	appendEvents(t, dir, Started(startedAt, 4312, 4300), Exited(finishedAt, 0))
	withdrawn, err := store.Withdraw(testID)
	if err != nil {
		t.Fatal(err)
	}
	// The process is gone with the first step, before its directory is.
	if _, err := store.Load(testID); !errors.Is(err, ErrNotFound) {
		t.Errorf("Load after the first step: %v, want ErrNotFound", err)
	}
	if _, err := os.Stat(string(withdrawn)); err != nil {
		t.Errorf("the first step removed the directory already: %v", err)
	}
	if err := withdrawn.Remove(); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(store.root); err != nil || len(entries) != 0 {
		t.Errorf("the store still holds %v (%v)", entries, err)
	}
	for _, id := range []string{testID, "../" + testID, ""} {
		if _, err := store.Withdraw(id); !errors.Is(err, ErrNotFound) {
			t.Errorf("Withdraw(%q) = %v, want ErrNotFound", id, err)
		}
	}
}

// A removal that was cut short after its first step leaves a directory that
// is no process, and is finished later.
func TestRemoveLeftovers(t *testing.T) {
	store, dir := created(t, Request{Argv: []string{"prog"}})
	if err := os.Rename(string(dir), string(dir)+removingMark); err != nil {
		t.Fatal(err)
	}
	if all, err := store.All(func(string, error) { t.Error("the half-removed process was read as a process") }); err != nil || len(all) != 0 {
		t.Errorf("All = %v, %v; want no process", all, err)
	}
	if _, err := store.Load(testID); !errors.Is(err, ErrNotFound) {
		t.Errorf("Load = %v, want ErrNotFound", err)
	}
	store.RemoveLeftovers(func(name string, err error) { t.Errorf("removing %s: %v", name, err) })
	if entries, err := os.ReadDir(store.root); err != nil || len(entries) != 0 {
		t.Errorf("the store still holds %v (%v)", entries, err)
	}
}
