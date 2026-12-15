//go:build !acceptance_bundle

package acceptance

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Hold the command open until all three streams are visible on disk.
// Reading everything only after exit would otherwise pass the same checks.
func controllerLive(t *testing.T, command func(*testing.T, string, []string, ...string) *exec.Cmd, kill, restart func()) {
	covers(t, "PROC-3", "PROC-4", "PROC-9", "LOG-1", "LOG-2", "LOG-3", "LOG-4", "ADR 0045", "ADR 0046")
	root := t.TempDir()
	results, log := filepath.Join(root, "results"), filepath.Join(root, "app.log")
	gate := newGate(t)
	marked := filepath.Join(root, "written")
	cmd := command(t, results, steps("out:early", "err:diagnostic", "hold:"+log, "put:first", "release:", "await:"+gate.path,
		"move:"+log+">"+log+".1", "hold:"+log, "put:second", "release:", "bytes:", "err:final", "mark:"+marked, "exit:7"),
		"--log", log+"*", "--heartbeat-seconds", "1", "--stream-timeout", "5", "--recovery-timeout", "10")
	var out, diagnostics bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &diagnostics
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	deadline := time.After(processTimeout)
	read := func(name string) string {
		b, _ := os.ReadFile(filepath.Join(results, name))
		return string(b)
	}
	for read("stdout") != "early" || read("stderr") != "diagnostic" || read("logs/000001") != "first" {
		select {
		case err := <-done:
			t.Fatalf("controller ended before gate: %v, %s", err, &diagnostics)
		case <-deadline:
			t.Fatal("missing live evidence before exit")
		case <-time.After(25 * time.Millisecond):
		}
	}
	if kill != nil {
		covers(t, "REL-4")
		kill()
		gate.open()
		awaitFile(t, marked)
		restart()
	} else {
		// Let a full five-second inactivity timeout pass. A follower that
		// misses quiet heartbeats could recover and still return every byte.
		select {
		case err := <-done:
			t.Fatalf("controller ended during silence: %v, %s", err, &diagnostics)
		case <-time.After(6 * time.Second):
		}
		gate.open()
	}
	select {
	case err := <-done:
		if cmd.ProcessState.ExitCode() != 1 {
			t.Fatalf("controller: %v, stdout %s, stderr %s", err, &out, &diagnostics)
		}
	case <-deadline:
		t.Fatal("controller did not finish")
	}
	if kill == nil && strings.Contains(diagnostics.String(), "connection lost") {
		t.Fatalf("healthy quiet stream reconnected: %s", &diagnostics)
	}
	var result struct {
		Outcome  string
		ExitCode int  `json:"exit_code"`
		Stdout   bool `json:"stdout_complete"`
		Stderr   bool `json:"stderr_complete"`
		Logs     bool `json:"logs_complete"`
	}
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.Outcome != "exited" || result.ExitCode != 7 || !result.Stdout || !result.Stderr || !result.Logs {
		t.Fatalf("summary %s (%v), stderr %s", &out, err, &diagnostics)
	}
	want := []byte("early")
	for i := range 256 {
		want = append(want, byte(i))
	}
	if read("stdout") != string(want) || read("stderr") != "diagnosticfinal" {
		t.Error("incorrect final captured bytes")
	}
	if read("logs/000001") != "first" || read("logs/000002") != "second" || exists(filepath.Join(results, "logs", "000003")) {
		t.Error("missing or duplicated log bytes after rotation")
	}
	journal := bytes.TrimSpace([]byte(read("logs/events.jsonl")))
	for line := range bytes.SplitSeq(journal, []byte("\n")) {
		if !json.Valid(line) {
			t.Fatalf("invalid journal entry %q", line)
		}
	}
}
