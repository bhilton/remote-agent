package tracker

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/internal/process"
	"github.com/bhilton/remote-agent/internal/testproc"
)

func TestTrackerRequiresInstanceID(t *testing.T) {
	if _, err := New(Options{Store: process.NewStore(storeRoot(t))}); err == nil {
		t.Fatal("accepted an empty serving instance ID")
	}
}

func TestStartRequiresServingInstance(t *testing.T) {
	f := fixtureWith(t, storeRoot(t), func(o *Options) {
		o.RunnerCommand = func(process.Dir) *exec.Cmd { t.Fatal("unexpected launch"); return nil }
	})
	before := f.ids
	for _, id := range []string{"", "fresh"} {
		for _, instance := range []string{"", "INSTANCE-A"} {
			r := &process.Request{RequestID: id, ExpectedInstanceID: instance, Argv: []string{"prog"}}
			p, created, err := f.Start(r)
			if created || p != nil {
				t.Fatalf("unexpected start: %v, created %t", p, created)
			}
			if instance == "" {
				if invalid, ok := errors.AsType[*process.InvalidError](err); !ok || invalid.Field != "expected_instance_id" {
					t.Errorf("missing instance: %v", err)
				}
			} else if !errors.Is(err, ErrAgentInstanceChanged) {
				t.Errorf("mismatched instance: %v", err)
			}
		}
	}
	if _, err := os.Stat(f.root); !errors.Is(err, os.ErrNotExist) || f.ids != before || len(f.byRequestID) != 0 {
		t.Fatalf("refusal consumed state: %v, %v", f.byRequestID, err)
	}
}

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

	restarted := fixtureWith(t, f.root, func(o *Options) { o.InstanceID = "replacement" })
	again, created, err = restarted.Start(request())
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("after a restart the repeated request gave %+v, created %v, %v; want the process %s", again, created, err, first.ID)
	}
	if !again.Finished() {
		t.Errorf("the repeated request reports the process as %s, want it as it is now", again.State)
	}
	changed := request()
	changed.ExpectedInstanceID = restarted.instanceID
	if _, _, err := restarted.Start(changed); !errors.Is(err, ErrRequestIDReused) {
		t.Fatalf("changed instance on replay: %v", err)
	}
	requirePage(t, "after repeat", restarted.page(Filter{}, "", 100), "", first.ID)
}

// The same request ID with other content is a mistake of the client. It
// must not be handed a process that does something else than it asked for.
func TestRequestIDCannotBeReusedForAnotherRequest(t *testing.T) {
	f := newFixture(t)
	first := standIn("exit:0")
	first.RequestID = "request-1"
	started := f.start(first)

	other := standIn("exit:1")
	other.RequestID = "request-1"
	for name, tracker := range map[string]*fixture{"same agent": f, "after a restart": fixtureAt(t, f.root, "")} {
		if _, _, err := tracker.Start(other); !errors.Is(err, ErrRequestIDReused) {
			t.Errorf("%s: error = %v, want ErrRequestIDReused", name, err)
		}
	}
	requirePage(t, "after repeat", f.page(Filter{}, "", 100), "", started.ID)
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

// A request that is not valid is refused before its request ID is looked at
// or anything is written: the store stays empty, a repeat is refused the same
// way, and the request ID is free for the request once it is put right.
func TestStartRefusesAnInvalidRequest(t *testing.T) {
	f := newFixture(t)
	for range 2 {
		_, _, err := f.Start(&process.Request{RequestID: "request-1"})
		if _, ok := errors.AsType[*process.InvalidError](err); !ok {
			t.Errorf("error = %v, want a *process.InvalidError", err)
		}
		if entries, _ := os.ReadDir(f.root); len(entries) != 0 {
			t.Errorf("a refused request left %d entries in the store", len(entries))
		}
	}
	valid := standIn("exit:0")
	valid.RequestID = "request-1"
	f.waitFinished(f.start(valid).ID)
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

// A runner that ends without recording anything may have run the command
// to completion on a full disk (verdictForLostRunner). The
// process is interrupted, as for any lost runner, and not start_failed. The
// detail says how the runner ended and points at its log.
func TestRunnerThatEndsBeforeItRecordsAStart(t *testing.T) {
	f := fixtureAt(t, storeRoot(t), faultEndEarly)
	p := f.waitFinished(f.start(standIn("exit:0")).ID)
	if p.Outcome != process.OutcomeInterrupted || p.InterruptReason != process.InterruptRunnerLost || p.ExitCode != nil {
		t.Errorf("got outcome %q for the reason %q, exit code %v; want interrupted because the runner was lost, and no exit code",
			p.Outcome, p.InterruptReason, p.ExitCode)
	}
	requireStartNotRecorded(t, p)
	if !strings.Contains(p.Detail, "exit status 7") {
		t.Errorf("the detail %q does not say how the runner ended", p.Detail)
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

// A new process sorts after everything in the store, also when the agent
// starts with a clock that is behind the newest ID there. A system under
// test can set its clock back (ADR 0023), and the list of processes and its
// pages go by the order of the IDs (ADR 0039): a process with an ID before
// the others would be listed as older than they are, and a client that
// continues a list after the newest ID it knows would never be shown it.
func TestNewIDSortsAfterTheStoreWhenTheClockIsBehind(t *testing.T) {
	root := storeRoot(t)
	// What an agent left that ran while the clock was a day ahead: a
	// process, and after it a directory whose request was lost.
	store := process.NewStore(root)
	ahead := time.Now().Add(24 * time.Hour)
	var ids process.IDs
	request := standIn("exit:0")
	if err := request.Normalize(); err != nil {
		t.Fatal(err)
	}
	listed := ids.Next(ahead)
	if _, err := store.Create(listed, request, ahead, ""); err != nil {
		t.Fatal(err)
	}
	newest := ids.Next(ahead)
	if _, err := store.Create(newest, request, ahead, ""); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, newest, "request.json")
	if err := os.Rename(path, path+".saved"); err != nil {
		t.Fatal(err)
	}
	// The missing request prevents launches but still counts for ID ordering.
	degraded := fixtureAt(t, root, "")
	if next := degraded.nextID(time.Now()); next <= newest {
		t.Errorf("next ID %s does not follow %s", next, newest)
	}
	if _, created, err := degraded.Start(standIn("exit:0")); created || !errors.Is(err, ErrRequestIndexIncomplete) {
		t.Fatalf("start with missing request: created %v, error %v", created, err)
	}
	if err := os.Rename(path+".saved", path); err != nil {
		t.Fatal(err)
	}

	f := fixtureAt(t, root, "")
	started := f.start(standIn("exit:0"))
	f.waitFinished(started.ID)
	if started.ID <= listed {
		t.Errorf("the new process has the ID %s, which sorts before the process %s that was accepted earlier", started.ID, listed)
	}
	if started.ID <= newest {
		t.Errorf("the new process has the ID %s, which does not sort after the newest ID in the store, %s", started.ID, newest)
	}
}

// nextID makes an ID the way the tracker does when it starts a process.
func (f *fixture) nextID(now time.Time) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ids.Next(now)
}

// timeOf returns the time part of an ID, which sorts as the time does.
func timeOf(id string) string { return id[:10] }

// When the clock is ahead of every ID in the store, or the store is empty
// or not there yet, a new ID carries the time of the clock.
func TestNewIDFollowsTheClockWhenItIsAhead(t *testing.T) {
	behind := storeRoot(t)
	var generator process.IDs
	old := generator.Next(time.Now().Add(-24 * time.Hour))
	if err := os.MkdirAll(filepath.Join(behind, old), 0o755); err != nil {
		t.Fatal(err)
	}
	empty := storeRoot(t)
	if err := os.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	stores := map[string]string{
		"a store behind the clock": behind,
		"an empty store":           empty,
		"no store yet":             storeRoot(t),
	}
	for name, root := range stores {
		f := fixtureAt(t, root, "")
		var reference process.IDs
		now := time.Now()
		id := f.nextID(now)
		if want := timeOf(reference.Next(now)); timeOf(id) != want {
			t.Errorf("%s: the new ID %s has the time part %s, want the clock's, %s", name, id, timeOf(id), want)
		}
	}
}

func TestRetryRequiresMatchingIdentityAndValidFingerprint(t *testing.T) {
	for _, tc := range []struct {
		name, field, replacement string
	}{
		{"changed ID", "request_id", `"r2"`},
		{"malformed fingerprint", "fingerprint", `"bad"`},
		{"non-string fingerprint", "fingerprint", `42`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			p := f.finishedWithRequestID("r1")
			path := filepath.Join(f.root, p.ID, "request.json")
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var record map[string]json.RawMessage
			if err := json.Unmarshal(data, &record); err != nil {
				t.Fatal(err)
			}
			record[tc.field] = json.RawMessage(tc.replacement)
			data, err = json.Marshal(record)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			// A changed ID disagrees with the existing index. A damaged
			// fingerprint must retain the ID even across an index rebuild.
			if tc.field == "fingerprint" {
				f = fixtureAt(t, f.root, "")
			}
			for _, step := range []string{"exit:0", "exit:1"} {
				r := standIn(step)
				r.RequestID = "r1"
				again, created, err := f.Start(r)
				if created {
					f.started = append(f.started, again.ID)
				}
				if created || err == nil || errors.Is(err, ErrRequestIDReused) {
					t.Errorf("%s: created %v, error %v, want read error", step, created, err)
				}
			}
		})
	}
}

func TestOnlyStartupDiscardsAbandonedCreations(t *testing.T) {
	f := newFixture(t)
	staged := filepath.Join(f.root, leftID+".creating")
	other := filepath.Join(f.root, "notes.creating")
	for _, dir := range []string{staged, other} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	f.RemoveExpired(time.Now())
	if _, err := os.Stat(staged); err != nil {
		t.Fatal(err)
	}
	fixtureAt(t, f.root, "")
	if _, err := os.Stat(staged); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("abandoned creation: %v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal(err)
	}
}
