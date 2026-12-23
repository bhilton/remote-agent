//go:build !acceptance_bundle

package acceptance

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

// The waiting POST has committed, but Python has never seen its process ID.
// Keep the agent down until the immediate replay has also failed.
func controllerSubmission(t *testing.T, a *Agent, command func(*testing.T, string, []string, ...string) *exec.Cmd, independent bool, restart func() *Agent) {
	covers(t, "REL-4", "PROC-1", "PROC-2", "PROC-12", "ADR 0027", "OPS-8", "ADR 0045", "ADR 0053")
	root := t.TempDir()
	mark, results := filepath.Join(root, "ran"), filepath.Join(root, "results")
	gate := newGate(t)
	// On failure uv can exit before Python closes the pipes. Bound both
	// the controller's retry loop and the wait for inherited handles.
	cmd := command(t, results, steps("mark:"+mark, "await:"+gate.path, "out:done"),
		"--submission-recovery-timeout", strconv.Itoa(int(processTimeout/time.Second)))
	cmd.WaitDelay = processTimeout
	var out bytes.Buffer
	var diagnostics lockedBuffer
	cmd.Stdout, cmd.Stderr = &out, &diagnostics
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var runErr error
	go func() { runErr = cmd.Wait(); close(done) }()
	t.Cleanup(func() { <-done })
	defer gate.open()
	deadline := time.After(processTimeout)
	var original client.Process
	for original.ID == "" || !strings.Contains(diagnostics.String(), "submission backoff") {
		select {
		case <-done:
			t.Fatalf("controller stopped before recovery: %v, %s", runErr, diagnostics.String())
		case <-deadline:
			t.Fatalf("no submission recovery: %s", diagnostics.String())
		case <-time.After(pollInterval):
		}
		if original.ID == "" && exists(mark) {
			all, err := a.Client.Processes(t.Context(), client.ProcessFilter{})
			if err != nil || len(all) != 1 {
				t.Fatalf("processes: %+v, %v", all, err)
			}
			original = *waitRunning(t, a, all[0].ID)
			if original.State != client.StateRunning || original.RequestID == "" {
				t.Fatalf("unexpected original process: %+v", original)
			}
			a.Kill()
		}
	}
	if independent {
		gate.open()
		requireOriginalExit(t, filepath.Join(a.StateDir, "processes", original.ID), deadline)
	}
	b := restart()
	if !independent {
		gate.open()
	}
	select {
	case <-done:
	case <-deadline:
		t.Fatal("controller did not recover")
	}
	requireLocal(t, mark, "run\n")
	msg := diagnostics.String()
	recovered := strings.Contains(strings.ToLower(msg), "submission recovered")
	if independent {
		requireTransitionProcesses(t, b, nil)
		requireNoProcessRecords(t, b)
		if cmd.ProcessState.ExitCode() != 2 || out.Len() != 0 || recovered ||
			!strings.Contains(strings.ToLower(msg), "submission outcome unknown") ||
			!strings.Contains(msg, "HTTP 409: agent_instance_changed") ||
			!strings.Contains(msg, "request_id="+original.RequestID) ||
			!strings.Contains(msg, "expected_instance_id="+a.InstanceID) {
			t.Fatalf("expected uncertain submission, got %v, stdout %q, stderr %q", runErr, &out, msg)
		}
		return
	}
	if runErr != nil || !recovered {
		t.Fatalf("controller: %v, %s", runErr, msg)
	}
	requireTransitionProcesses(t, b, map[string]string{original.RequestID: original.ID})
	var got struct {
		ID        string
		RequestID string `json:"request_id"`
		Outcome   string
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.ID != original.ID || got.RequestID != original.RequestID || got.Outcome != "exited" {
		t.Fatalf("unexpected recovered process: %s (%v)", &out, err)
	}
	requireLocal(t, filepath.Join(results, "stdout"), "done")
}

// Independent state cannot answer a lookup for the original process.
// Wait for the runner to release its lock before checking its final record.
func requireOriginalExit(t *testing.T, dir string, deadline <-chan time.Time) {
	t.Helper()
	lock, err := os.OpenFile(filepath.Join(dir, "runner.lock"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	for {
		free, err := probeRunnerLock(lock)
		if err != nil {
			t.Fatal(err)
		}
		if free {
			break
		}
		select {
		case <-deadline:
			t.Fatal("original runner did not exit")
		case <-time.After(pollInterval):
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, "runner.ndjson"))
	if err != nil {
		t.Fatal(err)
	}
	for line := range bytes.Lines(data) {
		var record struct {
			Event, Outcome string
			Exit           *int `json:"exit_code"`
		}
		if json.Unmarshal(line, &record) == nil && record.Event == "finished" && record.Outcome == "exited" && record.Exit != nil && *record.Exit == 0 {
			return
		}
	}
	t.Fatalf("no successful original exit in %s", data)
}
