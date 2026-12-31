package acceptance

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
	"golang.org/x/sys/windows"
)

// TestWindowsRunnerLossEndsJob checks the processes independently of the
// interrupted outcome. A replacement agent cannot confirm that a job drained.
func TestWindowsRunnerLossEndsJob(t *testing.T) {
	covers(t, "PROC-11", "REL-4", "ADR 0014", "ADR 0029")
	t.Parallel()
	for _, tc := range []struct {
		name   string
		policy string
		down   bool
	}{
		{"default-agent-down", "", true},
		{"explicit-stop", client.LeftoverStop, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := inConfigDir(t.TempDir())
			agent := startAgent(t, config)
			dir := t.TempDir()
			runner := filepath.Join(dir, "runner")
			child := filepath.Join(dir, "child")
			hold := newGate(t)
			started := startProcess(t, agent, client.StartRequest{
				ExpectedInstanceID: agent.InstanceID,
				LeftoverChildren:   tc.policy,
				Argv:               steps("ppid:"+runner, "spawn:pid:"+child+"|await:"+hold.path, "await:"+hold.path),
			})
			commandPID := waitRunning(t, agent, started.ID).PID
			awaitFile(t, child)
			childPID := readPID(t, child)

			// Open both handles while the helpers are gated. Reopening after
			// runner loss could observe a recycled PID.
			commandHandle := watchJobMember(t, commandPID)
			childHandle := watchJobMember(t, childPID)
			if tc.down {
				agent.Kill()
			}
			killRunner(t, runner)
			w := observeOnce(caseContext(t), *helperLimit, 10*time.Second)
			defer w.cancel()
			until, _ := w.ctx.Deadline()
			ms := max(0, time.Until(until).Milliseconds())
			event, err := windows.WaitForMultipleObjects([]windows.Handle{commandHandle, childHandle}, true, uint32(ms))
			if err != nil || event != windows.WAIT_OBJECT_0 || w.expired() {
				t.Fatalf("waiting for command %d and child %d after runner loss (%s): event %d, error %v", commandPID, childPID, w, event, err)
			}
			if tc.down {
				agent = startAgent(t, config)
			}
			requireInterrupted(t, waitFinished(t, agent, started.ID), client.InterruptRunnerLost)
		})
	}
}

func watchJobMember(t *testing.T, pid int) windows.Handle {
	t.Helper()
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { windows.CloseHandle(h) })
	if event, err := windows.WaitForSingleObject(h, 0); err != nil || event != uint32(windows.WAIT_TIMEOUT) {
		t.Fatalf("process %d before runner loss: event %d, error %v", pid, event, err)
	}
	return h
}
