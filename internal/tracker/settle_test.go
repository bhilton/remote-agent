package tracker

import (
	"context"
	"os"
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
// restarted, or the runner was lost before or after it started the command.
func TestStartSettlesWhatAnEarlierAgentLeft(t *testing.T) {
	cases := map[string]struct {
		recordedBoot, boot string
		started            bool
		outcome, reason    string
	}{
		"runner lost while the command ran":  {"boot-1", "boot-1", true, process.OutcomeInterrupted, process.InterruptRunnerLost},
		"runner lost before the start":       {"boot-1", "boot-1", false, process.OutcomeStartFailed, ""},
		"system restarted while it ran":      {"boot-1", "boot-2", true, process.OutcomeInterrupted, process.InterruptReboot},
		"system restarted before the start":  {"boot-1", "boot-2", false, process.OutcomeInterrupted, process.InterruptReboot},
		"record without a boot identity":     {"", "boot-2", true, process.OutcomeInterrupted, process.InterruptRunnerLost},
		"boot identity that cannot be read":  {"boot-1", "", true, process.OutcomeInterrupted, process.InterruptRunnerLost},
		"neither side has a boot identity":   {"", "", false, process.OutcomeStartFailed, ""},
		"another system on the same machine": {"linux:1", "windows:1", true, process.OutcomeInterrupted, process.InterruptReboot},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "processes")
			dir := left(t, root, tc.recordedBoot, tc.started)
			f := fixtureWith(t, root, bootedAs(tc.boot))

			if !dir.HasVerdict() {
				t.Fatal("the agent started without giving the process an outcome")
			}
			p, err := f.Get(leftID)
			if err != nil {
				t.Fatal(err)
			}
			if p.Outcome != tc.outcome || p.InterruptReason != tc.reason || p.ExitCode != nil || p.Detail == "" || p.FinishedAt.IsZero() {
				t.Errorf("got outcome %q for the reason %q, exit code %v, detail %q; want %q for %q with an explanation and no exit code",
					p.Outcome, p.InterruptReason, p.ExitCode, p.Detail, tc.outcome, tc.reason)
			}
			if !strings.Contains(f.log.String(), "a process has no runner") {
				t.Errorf("the log does not say that the process had no runner: %s", f.log.String())
			}
		})
	}
}

// A process whose runner holds the lock is picked up as it is. That also
// holds when the boot identity has changed: a runner cannot outlive a
// restart of the system, so the runner is believed and the agent warns.
func TestStartPicksUpAProcessWhoseRunnerLives(t *testing.T) {
	for name, boot := range map[string]string{"in the same boot": "boot-1", "with another boot identity": "boot-2"} {
		t.Run(name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "processes")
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
		root := filepath.Join(t.TempDir(), "processes")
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
		all, err := f.List(Filter{State: process.StateFinished})
		if err != nil || len(all) != 1 {
			t.Fatalf("List = %v, %v; want the one process, finished", all, err)
		}
		requireLost(t, all[0], nil)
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
		go func() { done <- f.output(leftID, Stdout).Follow(context.Background(), &received, 0, func() {}) }()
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
