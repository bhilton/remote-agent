package tracker

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bhilton/remote-agent/internal/process"
	"github.com/bhilton/remote-agent/internal/testproc"
)

func TestStartRunsTheProcess(t *testing.T) {
	f := newFixture(t)
	p := f.start(standIn("out:hello;err:problem;exit:3"))
	if !process.ValidID(p.ID) || p.Finished() && p.Outcome != process.OutcomeExited {
		t.Errorf("Start returned %+v", p)
	}
	finished := f.waitFinished(p.ID)
	requireExited(t, finished, 3)
	if got := copied(t, f.output(p.ID, Stdout), 0); got != "hello" {
		t.Errorf("stdout is %q, want hello", got)
	}
	if got := copied(t, f.output(p.ID, Stderr), 0); got != "problem" {
		t.Errorf("stderr is %q, want problem", got)
	}
	waitFor(t, "the log line about the end", func() bool { return strings.Contains(f.log.String(), "process finished") })
	if !strings.Contains(f.log.String(), `"process_id":"`+p.ID+`"`) {
		t.Errorf("the log does not name the process: %s", f.log.String())
	}
}

// A start with a request ID is safe to repeat: the second request starts
// nothing and gets the process of the first. That holds after an agent
// restart too, because the request ID is in the records.
func TestStartIsSafeToRepeat(t *testing.T) {
	f := newFixture(t)
	request := func() *process.Request {
		r := standIn("exit:0")
		r.RequestID = "request-1"
		return r
	}
	first := f.start(request())

	again, created, err := f.Start(request())
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("the repeated request gave %+v, created %v, %v; want the process %s", again, created, err, first.ID)
	}
	f.waitFinished(first.ID)

	restarted := fixtureAt(t, f.root, "")
	again, created, err = restarted.Start(request())
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("after a restart the repeated request gave %+v, created %v, %v; want the process %s", again, created, err, first.ID)
	}
	if !again.Finished() {
		t.Errorf("the repeated request reports the process as %s, want it as it is now", again.State)
	}
	if all, err := restarted.List(Filter{}); err != nil || len(all) != 1 {
		t.Errorf("there are %d processes (%v), want the one", len(all), err)
	}
}

// The same request ID with other content is a mistake of the client. It
// must not be handed a process that does something else than it asked for.
func TestRequestIDCannotBeReusedForAnotherRequest(t *testing.T) {
	f := newFixture(t)
	first := standIn("exit:0")
	first.RequestID = "request-1"
	f.start(first)

	other := standIn("exit:1")
	other.RequestID = "request-1"
	for name, tracker := range map[string]*fixture{"same agent": f, "after a restart": fixtureAt(t, f.root, "")} {
		if _, _, err := tracker.Start(other); !errors.Is(err, ErrRequestIDReused) {
			t.Errorf("%s: error = %v, want ErrRequestIDReused", name, err)
		}
	}
	if all, err := f.List(Filter{}); err != nil || len(all) != 1 {
		t.Errorf("there are %d processes (%v), want the one", len(all), err)
	}
}

func TestStartWithoutRequestIDAlwaysStarts(t *testing.T) {
	f := newFixture(t)
	first, second := f.start(standIn("exit:0")), f.start(standIn("exit:0"))
	if first.ID == second.ID {
		t.Errorf("two requests gave the one process %s", first.ID)
	}
	if first.ID > second.ID {
		t.Errorf("the IDs %s and %s are not in the order of the requests", first.ID, second.ID)
	}
}

func TestStartRefusesAnInvalidRequest(t *testing.T) {
	f := newFixture(t)
	_, _, err := f.Start(&process.Request{})
	var invalid *process.InvalidError
	if !errors.As(err, &invalid) {
		t.Errorf("error = %v, want a *process.InvalidError", err)
	}
	if entries, _ := os.ReadDir(f.root); len(entries) != 0 {
		t.Errorf("a refused request left %d entries in the store", len(entries))
	}
}

// The request is accepted and on disk when the runner turns out not to
// start. The process then needs an outcome, or it would look accepted for
// ever.
func TestRunnerThatCannotBeStarted(t *testing.T) {
	f := newFixture(t)
	f.runnerCommand = func(process.Dir) *exec.Cmd {
		return exec.Command(filepath.Join(t.TempDir(), "no-such-runner"))
	}
	p := f.start(standIn("exit:0"))
	if p.Outcome != process.OutcomeStartFailed || !strings.Contains(p.Detail, "runner") {
		t.Errorf("got state %s, outcome %q, detail %q; want start_failed that names the runner", p.State, p.Outcome, p.Detail)
	}
	if !strings.Contains(f.log.String(), "the runner could not be started") {
		t.Errorf("the log does not say that the runner could not be started: %s", f.log.String())
	}
}

// A runner that ends without recording anything never started the command.
// The agent gives the process its outcome and points at the runner's log.
func TestRunnerThatEndsBeforeItStartsTheCommand(t *testing.T) {
	f := fixtureAt(t, filepath.Join(t.TempDir(), "processes"), faultEndEarly)
	p := f.waitFinished(f.start(standIn("exit:0")).ID)
	if p.Outcome != process.OutcomeStartFailed || !strings.Contains(p.Detail, "runner.log") || p.ExitCode != nil {
		t.Errorf("got outcome %q, detail %q; want start_failed that points at runner.log", p.Outcome, p.Detail)
	}
	log, err := os.ReadFile(process.Dir(filepath.Join(f.root, p.ID)).RunnerLogFile())
	if err != nil || !strings.Contains(string(log), "ends early") {
		t.Errorf("runner.log holds %q (%v), want what the runner printed", log, err)
	}
}

// A runner that is lost while its command runs leaves the exit code unknown.
// The process is reported as interrupted, not as exited with a made-up code.
func TestRunnerLostWhileTheCommandRuns(t *testing.T) {
	f := newFixture(t)
	gate := f.gate()
	request := standIn(gate.await())
	// Nothing is captured, so that the command, which outlives its runner
	// here, holds no file in the temporary directory.
	request.Capture = process.Capture{Stdout: process.CaptureDiscard, Stderr: process.CaptureDiscard}
	p := f.start(request)
	command := f.waitRunning(p.ID).PID
	// The command outlives its runner, so nothing the tracker knows says
	// when it is gone. It must be before the test returns: the gate is in a
	// temporary directory, and a command that had not seen the gate open
	// before the directory was removed would wait for it to the end of its
	// lifetime, long after the tests.
	t.Cleanup(func() {
		gate.open()
		if !testproc.WaitGone(command, testTimeout) {
			t.Errorf("the command (process %d) was still running %s after the gate was opened", command, testTimeout)
		}
	})

	runner, err := os.FindProcess(f.runnerPID(p.ID))
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Kill(); err != nil {
		t.Fatalf("killing the runner: %v", err)
	}
	lost := f.waitFinished(p.ID)
	if lost.Outcome != process.OutcomeInterrupted || lost.ExitCode != nil || lost.Detail == "" {
		t.Errorf("got outcome %q, exit code %v, detail %q; want interrupted with a detail and no exit code", lost.Outcome, lost.ExitCode, lost.Detail)
	}
	if lost.PID == 0 {
		t.Error("the process ID of the command is lost with the runner")
	}
}

func TestList(t *testing.T) {
	f := newFixture(t)
	gate := f.gate()
	labelled := func(steps string, labels map[string]string) *process.Request {
		r := standIn(steps)
		r.Labels = labels
		return r
	}
	done := f.start(labelled("exit:0", map[string]string{"suite": "smoke", "run": "1"}))
	running := f.start(labelled(gate.await(), map[string]string{"suite": "smoke", "run": "2"}))
	other := f.start(labelled("exit:0", map[string]string{"suite": "full"}))
	f.waitFinished(done.ID)
	f.waitFinished(other.ID)
	f.waitRunning(running.ID)

	cases := map[string]struct {
		filter Filter
		want   []string
	}{
		"everything, oldest first": {Filter{}, []string{done.ID, running.ID, other.ID}},
		"by state":                 {Filter{State: process.StateRunning}, []string{running.ID}},
		"finished":                 {Filter{State: process.StateFinished}, []string{done.ID, other.ID}},
		"by label":                 {Filter{Labels: map[string]string{"suite": "smoke"}}, []string{done.ID, running.ID}},
		"by two labels":            {Filter{Labels: map[string]string{"suite": "smoke", "run": "2"}}, []string{running.ID}},
		"by label and state":       {Filter{State: process.StateFinished, Labels: map[string]string{"suite": "smoke"}}, []string{done.ID}},
		"label with another value": {Filter{Labels: map[string]string{"suite": "none"}}, nil},
		"label nobody has":         {Filter{Labels: map[string]string{"owner": ""}}, nil},
	}
	for name, tc := range cases {
		listed, err := f.List(tc.filter)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, p := range listed {
			got = append(got, p.ID)
		}
		if strings.Join(got, " ") != strings.Join(tc.want, " ") {
			t.Errorf("%s: got %v, want %v", name, got, tc.want)
		}
	}
}
