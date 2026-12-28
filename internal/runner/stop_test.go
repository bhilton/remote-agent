package runner

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/internal/process"
	"github.com/bhilton/remote-agent/internal/testproc"
)

func seconds(n int64) *int64 {
	return &n
}

// stopNow asks the runner to stop the process, the way the agent does.
// stopNow asks for the stop as the agent does, and returns the time that
// the request carries.
func (r *runnerUnderTest) stopNow() time.Time {
	r.t.Helper()
	at := time.Now().UTC()
	if err := r.dir.RequestStop(at); err != nil {
		r.t.Fatal(err)
	}
	return at
}

func requireStopped(t *testing.T, p *process.Process, outcome, reason string, forced bool) {
	t.Helper()
	if p.Outcome != outcome || p.Stop == nil || p.Stop.Reason != reason || p.Stop.Forced != forced {
		t.Fatalf("outcome %q with stop %+v (%s); want %q for the reason %q, forced: %v",
			p.Outcome, p.Stop, p.Detail, outcome, reason, forced)
	}
}

func requireGone(t *testing.T, what string, pid int) {
	t.Helper()
	if pid == 0 {
		t.Fatalf("%s did not report its process ID", what)
	}
	if !testproc.WaitGone(pid, testTimeout) {
		t.Fatalf("%s (process %d) was still running after %s", what, pid, testTimeout)
	}
}

// A stop asks the command to end and leaves it the grace period to do so.
// A command that ends in time keeps its own exit code (ADR 0014).
func TestStopAsksTheCommandToEnd(t *testing.T) {
	scratch := t.TempDir()
	request := standIn("handle:" + scratch + "/asked;touch:" + scratch + "/ready;await:" + scratch + "/never")
	request.GraceSeconds = seconds(20)
	r := startRunner(t, recorded(t, request))
	r.await(scratch + "/ready")
	asked := time.Now()
	requestedAt := r.stopNow()
	p := r.finish()

	requireStopped(t, p, process.OutcomeStopped, process.StopClient, false)
	if p.ExitCode == nil || *p.ExitCode != handledExit {
		t.Errorf("exit code %s, want the command's own, %d", describe(p.ExitCode), handledExit)
	}
	// The process reports this time from the moment of the request. The
	// runner notices the request later and must not replace it with its own.
	if !p.Stop.RequestedAt.Equal(requestedAt) {
		t.Errorf("the stop is on record for %s, want the time of the request, %s", p.Stop.RequestedAt, requestedAt)
	}
	if !r.exists(scratch + "/asked") {
		t.Error("the command did not receive the request to stop")
	}
	if took := time.Since(asked); took > 10*time.Second {
		t.Errorf("the stop took %s, although the command ended as soon as it was asked", took)
	}
	if p.Stop.RequestedAt.IsZero() || p.FinishedAt.Before(p.Stop.RequestedAt) {
		t.Errorf("stop requested at %s, finished at %s", p.Stop.RequestedAt, p.FinishedAt)
	}
}

// A command that does not end within the grace period is killed. Its exit
// code is then not its own and is left out.
func TestStopKillsACommandThatDoesNotEnd(t *testing.T) {
	scratch := t.TempDir()
	request := standIn("ignore:" + scratch + "/asked;pid:" + scratch + "/pid;touch:" + scratch + "/ready;await:" + scratch + "/never")
	request.GraceSeconds = seconds(1)
	r := startRunner(t, recorded(t, request))
	r.pidFiles = append(r.pidFiles, scratch+"/pid")
	r.await(scratch + "/ready")
	asked := time.Now()
	r.stopNow()
	p := r.finish()

	requireStopped(t, p, process.OutcomeStopped, process.StopClient, true)
	if p.ExitCode != nil {
		t.Errorf("exit code %s for a command that was killed, want none", describe(p.ExitCode))
	}
	if !r.exists(scratch + "/asked") {
		t.Error("the command was killed without being asked first")
	}
	if took := time.Since(asked); took < time.Second {
		t.Errorf("the command was killed after %s, before the grace period of one second was over", took)
	}
	requireGone(t, "the command", r.pidIn(scratch+"/pid"))
}

// A grace period of zero skips the request and kills at once.
func TestStopWithoutGraceKillsAtOnce(t *testing.T) {
	scratch := t.TempDir()
	request := standIn("handle:" + scratch + "/asked;touch:" + scratch + "/ready;await:" + scratch + "/never")
	request.GraceSeconds = seconds(0)
	r := startRunner(t, recorded(t, request))
	r.await(scratch + "/ready")
	r.stopNow()
	p := r.finish()

	requireStopped(t, p, process.OutcomeStopped, process.StopClient, true)
	if r.exists(scratch + "/asked") {
		t.Error("the command was asked to stop although the grace period is zero")
	}
}

// The runner enforces the deadline by itself: nothing asks it to.
func TestDeadlineStopsTheCommand(t *testing.T) {
	scratch := t.TempDir()
	request := standIn("handle:" + scratch + "/asked;await:" + scratch + "/never")
	request.TimeoutSeconds = 1
	request.GraceSeconds = seconds(20)
	started := time.Now()
	p, _ := ran(t, request)

	requireStopped(t, p, process.OutcomeTimedOut, process.StopTimeout, false)
	if p.ExitCode == nil || *p.ExitCode != handledExit {
		t.Errorf("exit code %s, want the command's own, %d", describe(p.ExitCode), handledExit)
	}
	if took := time.Since(started); took < time.Second {
		t.Errorf("the process was stopped after %s, before its deadline of one second", took)
	}
}

// A command that ends before its deadline is not touched by it.
func TestDeadlineLeavesACommandThatEndsInTime(t *testing.T) {
	request := standIn("exit:5")
	request.TimeoutSeconds = 3600
	p, _ := ran(t, request)
	requireExited(t, p, 5)
	if p.Stop != nil {
		t.Errorf("the process has a stop, %+v, although it ended by itself", p.Stop)
	}
}

// The deadline is for the command. One that passes after the command has
// ended, while leftover processes are being stopped, is no stop: they keep
// the grace period that began when the command ended (ADR 0031).
func TestDeadlineAfterTheCommandHasEnded(t *testing.T) {
	scratch := t.TempDir()
	child := "ignore:" + scratch + "/child-asked|pid:" + scratch + "/child-pid|touch:" + scratch + "/child-ready|await:" + scratch + "/never"
	request := standIn("spawn:" + child + ";await:" + scratch + "/child-ready;exit:3")
	request.TimeoutSeconds = 1
	request.GraceSeconds = seconds(2)
	r := startRunner(t, recorded(t, request))
	r.pidFiles = append(r.pidFiles, scratch+"/child-pid")
	p := r.finish()

	requireExited(t, p, 3)
	if p.Stop != nil {
		t.Errorf("the process has a stop, %+v, although the command ended before its deadline", p.Stop)
	}
	if took := p.FinishedAt.Sub(p.StartedAt); took < 2*time.Second {
		t.Errorf("the process finished %s after its start, before the grace period of two seconds was over", took)
	}
	requireGone(t, "the leftover process", r.pidIn(scratch+"/child-pid"))
}

// A stop is for the whole tree. A process that the command started and that
// does not end when asked is killed with the grace period, although the
// command itself ended in time and keeps its exit code (ADR 0014).
func TestStopReachesWhatTheCommandStarted(t *testing.T) {
	scratch := t.TempDir()
	child := "ignore:" + scratch + "/child-asked|pid:" + scratch + "/child-pid|touch:" + scratch + "/child-ready|await:" + scratch + "/never"
	// Publishing an unused parent marker can consume the entire grace
	// period under Windows load. Its exit code already proves receipt.
	request := standIn("handle:;spawn:" + child + ";await:" + scratch + "/never")
	request.GraceSeconds = seconds(3)
	r := startRunner(t, recorded(t, request))
	r.pidFiles = append(r.pidFiles, scratch+"/child-pid")
	r.await(scratch + "/child-ready")
	r.stopNow()
	p := r.finish()

	childAsked := r.exists(scratch + "/child-asked")
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("child marker present: %t, runner events:\n%s", childAsked, content(t, filepath.Join(string(r.dir), "runner.ndjson")))
		}
	})
	requireStopped(t, p, process.OutcomeStopped, process.StopClient, true)
	if p.ExitCode == nil || *p.ExitCode != handledExit {
		t.Errorf("parent exit code %s, want %d (stop took %s, stderr: %q)",
			describe(p.ExitCode), handledExit, p.FinishedAt.Sub(p.Stop.RequestedAt), content(t, r.dir.StderrFile()))
	}
	if !childAsked {
		t.Error("the process that the command started was not asked to stop")
	}
	requireGone(t, "the process that the command started", r.pidIn(scratch+"/child-pid"))
}

// A stop that was asked for before the runner got to start the command is
// carried out by not starting it.
func TestStopBeforeTheCommandStarts(t *testing.T) {
	scratch := t.TempDir()
	dir := recorded(t, standIn("touch:"+scratch+"/ran"))
	if err := dir.RequestStop(time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	r := startRunner(t, dir)
	p := r.finish()

	requireStopped(t, p, process.OutcomeStopped, process.StopClient, false)
	if p.PID != 0 || !p.StartedAt.IsZero() || p.ExitCode != nil {
		t.Errorf("a command that was never started has process ID %d, start time %s, exit code %s", p.PID, p.StartedAt, describe(p.ExitCode))
	}
	if r.exists(scratch + "/ran") {
		t.Error("the command ran although a stop was asked for before it started")
	}
}

// When the command exits, what it left running is stopped, and the process
// is finished only then. The exit code is the command's (ADR 0018).
func TestLeftoverProcessesAreStopped(t *testing.T) {
	scratch := t.TempDir()
	child := "handle:" + scratch + "/child-asked|pid:" + scratch + "/child-pid|touch:" + scratch + "/child-ready|await:" + scratch + "/never"
	request := standIn("spawn:" + child + ";await:" + scratch + "/child-ready;exit:3")
	request.GraceSeconds = seconds(20)
	r := startRunner(t, recorded(t, request))
	r.pidFiles = append(r.pidFiles, scratch+"/child-pid")
	p := r.finish()

	requireExited(t, p, 3)
	if p.LeftoverStopped != 1 {
		t.Errorf("%d leftover processes were stopped, want 1", p.LeftoverStopped)
	}
	if p.Stop != nil {
		t.Errorf("the process has a stop, %+v, although the command ended by itself", p.Stop)
	}
	if !r.exists(scratch + "/child-asked") {
		t.Error("the leftover process was not asked to stop before it was ended")
	}
	// The runner has exited, so the process is reported as finished. By
	// then nothing of it may be left.
	if pid := r.pidIn(scratch + "/child-pid"); !testproc.WaitGone(pid, 0) {
		t.Errorf("the leftover process %d was still running when the process was finished", pid)
	}
}

// A leftover process that does not end when asked is killed after the grace
// period.
func TestLeftoverProcessesThatDoNotEndAreKilled(t *testing.T) {
	scratch := t.TempDir()
	child := "ignore:" + scratch + "/child-asked|pid:" + scratch + "/child-pid|touch:" + scratch + "/child-ready|await:" + scratch + "/never"
	request := standIn("spawn:" + child + ";await:" + scratch + "/child-ready;exit:0")
	request.GraceSeconds = seconds(1)
	r := startRunner(t, recorded(t, request))
	r.pidFiles = append(r.pidFiles, scratch+"/child-pid")
	p := r.finish()

	requireExited(t, p, 0)
	if p.LeftoverStopped != 1 {
		t.Errorf("%d leftover processes were stopped, want 1", p.LeftoverStopped)
	}
	requireGone(t, "the leftover process", r.pidIn(scratch+"/child-pid"))
}

// A stop request that arrives while the runner stops leftover processes
// changes nothing about when they are ended. They were asked to end when the
// command exited and are killed once the grace period that began then is
// over, which is no later than a stop would kill them. The command ended by
// itself, so the process has exited, and it reports that a stop was asked
// for (ADR 0031).
func TestStopRequestWhileLeftoverProcessesAreStopped(t *testing.T) {
	scratch := t.TempDir()
	child := "ignore:" + scratch + "/child-asked|pid:" + scratch + "/child-pid|touch:" + scratch + "/child-ready|await:" + scratch + "/never"
	request := standIn("spawn:" + child + ";await:" + scratch + "/child-ready;exit:3")
	request.GraceSeconds = seconds(1)
	r := startRunner(t, recorded(t, request))
	r.pidFiles = append(r.pidFiles, scratch+"/child-pid")
	// The child is asked to end only once the command has exited.
	r.await(scratch + "/child-asked")
	at := r.stopNow()
	p := r.finish()

	requireExited(t, p, 3)
	if p.LeftoverStopped != 1 {
		t.Errorf("%d leftover processes were stopped, want 1", p.LeftoverStopped)
	}
	if p.Stop == nil || p.Stop.Reason != process.StopClient || !p.Stop.RequestedAt.Equal(at) || !p.Stop.Forced {
		t.Errorf("stop %+v, want the request of the client at %s on record, with force used", p.Stop, at)
	}
	// The grace period began after the start, so a process that finished
	// sooner than one grace period after it had its leftovers killed early.
	if took := p.FinishedAt.Sub(p.StartedAt); took < time.Second {
		t.Errorf("the process finished %s after its start, before the grace period of one second was over", took)
	}
	requireGone(t, "the leftover process", r.pidIn(scratch+"/child-pid"))
}

// With "keep", what the command left running stays, and the process is
// finished as soon as the command has exited.
func TestLeftoverProcessesAreKeptOnRequest(t *testing.T) {
	scratch := t.TempDir()
	child := "handle:" + scratch + "/child-asked|pid:" + scratch + "/child-pid|touch:" + scratch + "/child-ready|await:" + scratch + "/release"
	request := standIn("spawn:" + child + ";await:" + scratch + "/child-ready;exit:3")
	request.LeftoverChildren = process.LeftoverKeep
	r := startRunner(t, recorded(t, request))
	r.pidFiles = append(r.pidFiles, scratch+"/child-pid")
	p := r.finish()

	requireExited(t, p, 3)
	if p.LeftoverStopped != 0 {
		t.Errorf("%d leftover processes were stopped, want none", p.LeftoverStopped)
	}
	pid := r.pidIn(scratch + "/child-pid")
	if r.exists(scratch+"/child-asked") || testproc.WaitGone(pid, 200*time.Millisecond) {
		t.Fatal("the process that was to be kept was asked to stop, or is gone")
	}
	// The kept process is let go, and must then end by itself: it is no
	// longer anybody's to stop.
	writeFile(scratch+"/release", "")
	requireGone(t, "the kept process", pid)
}

// The runner holds the runner lock for as long as it lives, which is how an
// agent knows that it does (ADR 0029).
func TestRunnerHoldsTheLockWhileItLives(t *testing.T) {
	scratch := t.TempDir()
	r := startRunner(t, recorded(t, standIn("touch:"+scratch+"/ready;await:"+scratch+"/release")))
	r.await(scratch + "/ready")
	if unlock, err := r.dir.LockRunner(); !errors.Is(err, process.ErrLocked) {
		if err == nil {
			unlock()
		}
		t.Fatalf("taking the lock of a living runner: %v, want ErrLocked", err)
	}
	writeFile(scratch+"/release", "")
	r.finish()
	unlock, err := r.dir.LockRunner()
	if err != nil {
		t.Fatalf("taking the lock after the runner has exited: %v", err)
	}
	unlock()
}

// A runner that starts after an agent has given the process an outcome does
// not start the command: the process is already reported as over.
func TestRunnerDoesNotStartACommandAfterAVerdict(t *testing.T) {
	scratch := t.TempDir()
	dir := recorded(t, standIn("touch:"+scratch+"/ran"))
	verdict := process.Verdict{Time: time.Now().UTC(), Outcome: process.OutcomeStartFailed, Detail: "given by the test"}
	if err := dir.WriteVerdict(verdict); err != nil {
		t.Fatal(err)
	}
	r := startRunner(t, dir)
	p := r.finish()
	if p.Outcome != process.OutcomeStartFailed || p.Detail != "given by the test" {
		t.Errorf("outcome %q (%s), want the verdict to stand", p.Outcome, p.Detail)
	}
	if r.exists(scratch + "/ran") {
		t.Error("the command ran although the process already had an outcome")
	}
}
