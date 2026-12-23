package tracker

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/internal/process"
)

const leftID = "01ARYZ6S410000000000000000"

// left writes the records of a process as an earlier agent and its runner
// leave them when both are gone: accepted during the boot with the given
// identity and, when started is set, with its command started. Nothing
// holds its runner lock.
func left(t *testing.T, root, bootID string, started bool) process.Dir {
	t.Helper()
	request := &process.Request{Argv: []string{"prog"}}
	if err := request.Normalize(); err != nil {
		t.Fatal(err)
	}
	dir, err := process.NewStore(root).Create(leftID, request, time.Now().UTC(), bootID)
	if err != nil {
		t.Fatal(err)
	}
	if started {
		journal, err := process.OpenJournal(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer journal.Close()
		if err := journal.Append(process.Started(time.Now().UTC(), 4312, 4300)); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func bootedAs(id string) func(*Options) {
	return func(opts *Options) { opts.BootID = id }
}

// An agent that starts gives every process that has no outcome and no
// runner the outcome that fits what is known (ADR 0029): the system was
// restarted, or the runner was lost. Either way the process is interrupted,
// whether or not a start is on record; verdictForLostRunner says why a
// missing start does not make it start_failed.
func TestStartSettlesWhatAnEarlierAgentLeft(t *testing.T) {
	cases := map[string]struct {
		recordedBoot, boot string
		started            bool
		reason             string
	}{
		"runner lost while the command ran":  {"boot-1", "boot-1", true, process.InterruptRunnerLost},
		"runner lost before the start":       {"boot-1", "boot-1", false, process.InterruptRunnerLost},
		"system restarted while it ran":      {"boot-1", "boot-2", true, process.InterruptReboot},
		"system restarted before the start":  {"boot-1", "boot-2", false, process.InterruptReboot},
		"record without a boot identity":     {"", "boot-2", true, process.InterruptRunnerLost},
		"boot identity that cannot be read":  {"boot-1", "", true, process.InterruptRunnerLost},
		"neither side has a boot identity":   {"", "", false, process.InterruptRunnerLost},
		"another system on the same machine": {"linux:1", "windows:1", true, process.InterruptReboot},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			root := storeRoot(t)
			dir := left(t, root, tc.recordedBoot, tc.started)
			f := fixtureWith(t, root, bootedAs(tc.boot))

			if !dir.HasVerdict() {
				t.Fatal("the agent started without giving the process an outcome")
			}
			p, err := f.Get(leftID)
			if err != nil {
				t.Fatal(err)
			}
			if p.Outcome != process.OutcomeInterrupted || p.InterruptReason != tc.reason || p.ExitCode != nil || p.Detail == "" || p.FinishedAt.IsZero() {
				t.Errorf("got outcome %q for the reason %q, exit code %v, detail %q; want interrupted for %q with an explanation and no exit code",
					p.Outcome, p.InterruptReason, p.ExitCode, p.Detail, tc.reason)
			}
			if tc.reason == process.InterruptRunnerLost && !tc.started {
				requireStartNotRecorded(t, p)
			}
			if !strings.Contains(f.log.String(), "a process has no runner") {
				t.Errorf("the log does not say that the process had no runner: %s", f.log.String())
			}
		})
	}
}

// requireStartNotRecorded checks what a process says when its runner was
// lost before it recorded a start: no start is reported, and the detail
// says the command may have run and where the runner's own messages are.
func requireStartNotRecorded(t *testing.T, p *process.Process) {
	t.Helper()
	if !p.StartedAt.IsZero() || p.PID != 0 {
		t.Errorf("the process reports a start at %s with process ID %d; none was recorded", p.StartedAt, p.PID)
	}
	for _, want := range []string{"before it recorded a start", "the command may have run", "runner.log"} {
		if !strings.Contains(p.Detail, want) {
			t.Errorf("the detail %q does not say %q", p.Detail, want)
		}
	}
}

// A process whose runner holds the lock is picked up as it is. That also
// holds when the boot identity has changed: a runner cannot outlive a
// restart of the system, so the runner is believed and the agent warns.
func TestStartPicksUpAProcessWhoseRunnerLives(t *testing.T) {
	for name, boot := range map[string]string{"in the same boot": "boot-1", "with another boot identity": "boot-2"} {
		t.Run(name, func(t *testing.T) {
			root := storeRoot(t)
			dir := left(t, root, "boot-1", true)
			// The test stands in for the runner.
			unlock, err := dir.LockRunner()
			if err != nil {
				t.Fatal(err)
			}
			defer unlock()
			f := fixtureWith(t, root, bootedAs(boot))

			p, err := f.Get(leftID)
			if err != nil || p.State != process.StateRunning || dir.HasVerdict() {
				t.Fatalf("got %+v, %v, verdict: %v; want the process running and no verdict", p, err, dir.HasVerdict())
			}
			if warned := strings.Contains(f.log.String(), "the boot identity has changed"); warned != (boot != "boot-1") {
				t.Errorf("warned about the boot identity: %v; the log: %s", warned, f.log.String())
			}
		})
	}
}

// A runner of an earlier agent can be lost at any later time. Nothing tells
// this agent, so every read looks: the process must not stay unfinished for
// a client that asks, waits or follows its output.
func TestRunnerOfAnEarlierAgentIsLostLater(t *testing.T) {
	lost := func(t *testing.T) (*fixture, func()) {
		root := storeRoot(t)
		dir := left(t, root, "boot-1", true)
		if err := os.WriteFile(dir.StdoutFile(), []byte("so far"), 0o600); err != nil {
			t.Fatal(err)
		}
		unlock, err := dir.LockRunner()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(unlock)
		return fixtureWith(t, root, bootedAs("boot-1")), unlock
	}
	requireLost := func(t *testing.T, p *process.Process, err error) {
		t.Helper()
		if err != nil || p.Outcome != process.OutcomeInterrupted || p.InterruptReason != process.InterruptRunnerLost {
			t.Errorf("got %+v, %v; want the process interrupted because its runner was lost", p, err)
		}
	}

	t.Run("get", func(t *testing.T) {
		f, loseRunner := lost(t)
		if p, err := f.Get(leftID); err != nil || p.Finished() {
			t.Fatalf("while the runner lives: %+v, %v", p, err)
		}
		loseRunner()
		p, err := f.Get(leftID)
		requireLost(t, p, err)
	})
	t.Run("list", func(t *testing.T) {
		f, loseRunner := lost(t)
		loseRunner()
		page := f.page(Filter{State: process.StateFinished}, "", 100)
		if len(page.Processes) != 1 {
			t.Fatalf("List = %+v, want the one process, finished", page)
		}
		requireLost(t, page.Processes[0], nil)
	})
	t.Run("wait", func(t *testing.T) {
		f, loseRunner := lost(t)
		time.AfterFunc(50*time.Millisecond, loseRunner)
		p, err := f.Wait(context.Background(), leftID, testTimeout)
		requireLost(t, p, err)
	})
	t.Run("follow", func(t *testing.T) {
		f, loseRunner := lost(t)
		var received lockedBuffer
		done := make(chan error, 1)
		go func() { done <- f.output(leftID, Stdout).Follow(context.Background(), &received, 0, func() {}, nil) }()
		waitFor(t, "the first bytes", func() bool { return received.String() == "so far" })
		loseRunner()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("the followed read ended with %v, want a normal end: the process is finished", err)
			}
		case <-time.After(testTimeout):
			t.Fatal("the followed read stayed open after the runner was lost")
		}
	})
}

// A process that this agent started is not looked at this way: the agent
// waits for its runner. A read right after the start, before the runner has
// taken its lock, must not take the missing lock for a lost runner.
func TestReadRightAfterTheStartDoesNotGiveAnOutcome(t *testing.T) {
	f := newFixture(t)
	for range 20 {
		p := f.start(standIn("exit:5"))
		if _, err := f.Get(p.ID); err != nil {
			t.Fatal(err)
		}
		requireExited(t, f.waitFinished(p.ID), 5)
	}
}

// Keep the records readable and the runner lock usable while preventing a
// verdict write. The full-volume acceptance case checks ENOSPC itself.
func TestVerdictWriteFailure(t *testing.T) {
	f := newFixture(t)
	var dir process.Dir
	f.runnerCommand = func(d process.Dir) *exec.Cmd {
		dir = d
		unlock, err := dir.LockRunner()
		if err != nil {
			t.Fatal(err)
		}
		unlock()
		if err := os.Chmod(string(dir), 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := os.Chmod(string(dir), 0o700); err != nil {
				t.Error(err)
			}
		})
		if err := os.WriteFile(dir.StdoutFile(), nil, 0o600); err == nil {
			t.Skip("directory permissions do not prevent writes")
		} else if !errors.Is(err, os.ErrPermission) {
			t.Fatal(err)
		}
		return exec.Command(filepath.Join(t.TempDir(), "no-such-runner"))
	}
	check := func(op string, err error) {
		t.Helper()
		if !errors.Is(err, os.ErrPermission) || !strings.Contains(err.Error(), "verdict.json") {
			t.Errorf("%s: got %v, want permission error writing verdict.json", op, err)
		}
	}
	request := &process.Request{ExpectedInstanceID: f.instanceID, RequestID: "reserved", Argv: []string{"prog"}}
	_, created, err := f.Start(request)
	check("start", err)
	id := filepath.Base(string(dir))
	if !created || f.changes.owns(id) {
		t.Fatal("failed launch should leave an accepted request without a runner")
	}
	_, err = f.Get(id)
	check("get", err)
	_, err = f.Wait(t.Context(), id, 0)
	check("wait", err)
	_, err = f.List(Filter{}, "", 1, func(*process.Process, string) (bool, error) {
		t.Error("listed an unsettled process")
		return true, nil
	})
	check("list", err)
	_, _, err = f.Start(request)
	check("repeat", err)
	if _, _, err := f.Start(&process.Request{ExpectedInstanceID: f.instanceID, RequestID: request.RequestID, Argv: []string{"other"}}); !errors.Is(err, ErrRequestIDReused) {
		t.Errorf("changed request: %v, want ErrRequestIDReused", err)
	}
	restarted := fixtureAt(t, f.root, "")
	if log := restarted.log.String(); !strings.Contains(log, "verdict.json") || strings.Contains(log, "process picked up") {
		t.Errorf("wrong startup diagnostic: %s", log)
	}
	if err := os.Chmod(string(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	p, created, err := f.Start(request)
	if err != nil || created || p.ID != id || p.InterruptReason != process.InterruptRunnerLost || !dir.HasVerdict() {
		t.Fatalf("repeat after recovery: %+v, created %v, %v", p, created, err)
	}
}
