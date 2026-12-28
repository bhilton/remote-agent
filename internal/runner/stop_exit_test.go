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

func zeroGraceRun(t *testing.T) *run {
	t.Helper()
	request := standIn("exit:0")
	request.GraceSeconds = seconds(0)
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

func TestStopKeepsLateVoluntaryExit(t *testing.T) {
	r := zeroGraceRun(t)
	cmd := standInCommand("exit:21")
	err := cmd.Run()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 21 {
		t.Fatalf("stand-in exit: %v", err)
	}
	exited := make(chan exit, 1)
	tree := lateExitTree{publish: func() { exited <- exit{err: err} }}
	event := r.stop(process.StopClient, now(), cmd, exited, tree)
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
					exited <- exit{err: err}
				}
			}}
			if test.before {
				exited <- exit{err: err}
			}
			event := r.stop(process.StopTimeout, now(), cmd, exited, tree)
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
