//go:build !acceptance_bundle

package acceptance

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

// The waiting POST has committed, but Python has never seen its process ID.
// Keep the agent down until the immediate replay has also failed.
func controllerSubmission(t *testing.T, a *Agent, command func(*testing.T, string, []string, ...string) *exec.Cmd, restart func()) {
	covers(t, "REL-4", "PROC-1", "PROC-2", "PROC-12", "ADR 0027", "ADR 0045")
	root := t.TempDir()
	mark, results := filepath.Join(root, "ran"), filepath.Join(root, "results")
	gate := newGate(t)
	cmd := command(t, results, steps("mark:"+mark, "await:"+gate.path, "out:done"))
	var out bytes.Buffer
	var diagnostics lockedBuffer
	cmd.Stdout, cmd.Stderr = &out, &diagnostics
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	deadline := time.After(processTimeout)
	var original client.Process
	for original.ID == "" || !strings.Contains(diagnostics.String(), "submission backoff") {
		select {
		case err := <-done:
			t.Fatalf("controller stopped before recovery: %v, %s", err, diagnostics.String())
		case <-deadline:
			t.Fatalf("no submission recovery: %s", diagnostics.String())
		case <-time.After(pollInterval):
		}
		if original.ID == "" && exists(mark) {
			all, err := a.Client.Processes(t.Context(), client.ProcessFilter{})
			if err != nil || len(all) != 1 {
				t.Fatalf("processes: %+v, %v", all, err)
			}
			original = all[0]
			a.Kill()
		}
	}
	restart()
	gate.open()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("controller: %v, %s", err, diagnostics.String())
		}
	case <-deadline:
		t.Fatal("controller did not recover")
	}
	var got struct {
		ID        string
		RequestID string `json:"request_id"`
		Outcome   string
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.ID != original.ID || got.RequestID != original.RequestID || got.Outcome != "exited" {
		t.Fatalf("unexpected recovered process: %s (%v)", &out, err)
	}
	requireLocal(t, mark, "run\n")
	requireLocal(t, filepath.Join(results, "stdout"), "done")
}
