package runner

import (
	"io"
	"os"
	"os/exec"
	"testing"

	"github.com/bhilton/remote-agent/internal/process"
)

// A slow waiter can publish the command's own result after the runner
// starts forcing its children. Control delivery without relying on timing.
type lateExitTree struct {
	processTree
	publish func()
}

func (t lateExitTree) kill() error {
	t.publish()
	return nil
}

func (lateExitTree) alive() bool { return false }

// The tree empties on its own while the force request fails.
type failingTree struct {
	processTree
	dir    process.Dir
	atKill *process.Process
}

func (tree *failingTree) kill() error {
	p, err := tree.dir.Load()
	if err != nil {
		return err
	}
	tree.atKill = p
	return os.ErrPermission
}

func (tree *failingTree) count() int {
	if tree.atKill != nil {
		return 0
	}
	return 3
}

func (*failingTree) alive() bool { return false }

func zeroGraceRun(t *testing.T) *run {
	t.Helper()
	request := standIn("exit:0")
	request.GraceSeconds = seconds(0)
	return stopRun(t, request)
}

func stopRun(t *testing.T, request process.Request) *run {
	t.Helper()
	dir := recorded(t, request)
	record, err := dir.ReadRequest()
	if err != nil {
		t.Fatal(err)
	}
	journal, err := process.OpenJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { journal.Close() })
	return &run{dir: dir, request: record, journal: journal, log: io.Discard}
}

func standInCommand(steps string) *exec.Cmd {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), commandVar+"="+steps, "GORACE=atexit_sleep_ms=0")
	return cmd
}

func TestStopRecordsEscalationBeforeFailedForce(t *testing.T) {
	r := zeroGraceRun(t)
	cmd := standInCommand("exit:21")
	exited := make(chan exit, 1)
	exited <- commandExit(cmd, cmd.Run())
	if cmd.ProcessState == nil {
		t.Fatal("missing command status")
	}
	r.record(process.Started(now(), cmd.Process.Pid, os.Getpid()))
	tree := &failingTree{dir: r.dir}
	r.record(r.stop(process.StopClient, now(), exited, tree))
	if p := tree.atKill; p == nil || p.State != process.StateRunning || p.Stop == nil || !p.Stop.Forced {
		t.Fatalf("want recorded escalation before force, got %+v", p)
	}
	p, err := r.dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	requireStopped(t, p, process.OutcomeStopped, process.StopClient, true)
	if p.ExitCode == nil || *p.ExitCode != 21 {
		t.Errorf("exit code %s, want 21", describe(p.ExitCode))
	}
}

func TestFailedCleanupKeepsInitialCountWithoutStop(t *testing.T) {
	r := zeroGraceRun(t)
	cmd := standInCommand("exit:0")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	r.record(process.Started(now(), cmd.Process.Pid, os.Getpid()))
	tree := &failingTree{dir: r.dir}
	r.record(r.afterExit(commandExit(cmd, nil), tree))
	if tree.atKill == nil || tree.atKill.Stop != nil {
		t.Fatalf("want cleanup without a stop, got %+v", tree.atKill)
	}
	p, err := r.dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	requireExited(t, p, 0)
	if p.LeftoverStopped != 3 || p.Stop != nil {
		t.Errorf("got %d leftovers and stop %+v, want three and no stop", p.LeftoverStopped, p.Stop)
	}
}

func TestStopKeepsLateVoluntaryExit(t *testing.T) {
	r := zeroGraceRun(t)
	cmd := standInCommand("exit:21")
	err := cmd.Run()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 21 {
		t.Fatalf("stand-in exit: %v", err)
	}
	exited := make(chan exit, 1)
	tree := lateExitTree{publish: func() { exited <- commandExit(cmd, err) }}
	event := r.stop(process.StopClient, now(), exited, tree)
	if event.ExitCode == nil || *event.ExitCode != 21 {
		t.Fatalf("exit code %s, want 21", describe(event.ExitCode))
	}
}

// Deliver the same real status on either side of the force operation.
// Only a result available before force proves who supplied a matching code.
func TestStopExitAtForce(t *testing.T) {
	for _, test := range []struct {
		name, steps string
		before      bool
		want        int64
	}{
		{"already exited", matchingSteps, true, matchingCode},
		{"indistinguishable", matchingSteps, false, -1},
		{"ordinary exit 137", "exit:137", false, 137},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := zeroGraceRun(t)
			cmd := standInCommand(test.steps)
			err := cmd.Run()
			if cmd.ProcessState == nil {
				t.Fatal(err)
			}
			exited := make(chan exit, 1)
			tree := lateExitTree{publish: func() {
				if !test.before {
					exited <- commandExit(cmd, err)
				}
			}}
			if test.before {
				exited <- commandExit(cmd, err)
			}
			event := r.stop(process.StopTimeout, now(), exited, tree)
			if test.want < 0 {
				if event.ExitCode != nil {
					t.Errorf("ambiguous exit code %d, want none", *event.ExitCode)
				}
			} else if event.ExitCode == nil || *event.ExitCode != test.want {
				t.Errorf("exit code %s, want %d", describe(event.ExitCode), test.want)
			}
		})
	}
}

// An unavailable status must never turn into a successful exit with code zero.
func TestWaitFailureHasNoExitCode(t *testing.T) {
	failed := commandExit(&exec.Cmd{}, os.ErrPermission)
	t.Run("natural", func(t *testing.T) {
		request := standIn("exit:0")
		request.LeftoverChildren = process.LeftoverKeep
		r := stopRun(t, request)
		event := r.supervise(&started{wait: func() exit { return failed }})
		if event.Outcome != process.OutcomeInterrupted || event.ExitCode != nil || event.Detail == "" {
			t.Fatalf("expected interruption with wait failure, got %+v", event)
		}
	})
	t.Run("after force", func(t *testing.T) {
		r := zeroGraceRun(t)
		exited := make(chan exit, 1)
		tree := lateExitTree{publish: func() { exited <- failed }}
		event := r.stop(process.StopClient, now(), exited, tree)
		if event.Outcome != process.OutcomeStopped || event.ExitCode != nil {
			t.Fatalf("expected stop without exit code, got %+v", event)
		}
	})
}
