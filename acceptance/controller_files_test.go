//go:build !acceptance_bundle

package acceptance

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func controllerFiles(t *testing.T, a *Agent, controller func(*testing.T, ...string) *exec.Cmd, restart func()) {
	covers(t, "FILE-1", "FILE-2", "ADR 0032", "ADR 0045")
	dir := t.TempDir()
	source := filepath.Join(dir, "source")
	// The agent cleans the path before reporting it. Preserve the caller's
	// spelling for later resumes, even when the reply omits the dot.
	remote := dir + "/./dump +#%&.bin"
	target := filepath.Join(dir, "download")
	data := bytes.Repeat([]byte{0, 255, 13, 10, 42}, 50001)
	check := func(op, verification string, offset int, args ...string) {
		t.Helper()
		cmd := controller(t, args...)
		var diagnostics bytes.Buffer
		cmd.Stderr = &diagnostics
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%s: %v, %s", op, err, &diagnostics)
		}
		var got struct {
			Operation, Verification, Path, SHA256 string
			Size                                  int
			ResumedFrom                           *int `json:"resumed_from"`
		}
		digest := ""
		if verification == "sha256" {
			digest = sumOf(string(data))
		}
		if json.Unmarshal(out, &got) != nil || got.Operation != op || got.Path != remote ||
			got.Size != len(data) || got.Verification != verification || got.SHA256 != digest ||
			(op == "download" && (got.ResumedFrom == nil || *got.ResumedFrom != offset)) {
			t.Fatalf("unexpected %s summary: %s", op, out)
		}
	}
	writeLocal(t, source, string(data))
	check("upload", "sha256", 0, "--upload", source, remote)
	requireLocal(t, remote, string(data))
	check("download", "metadata", 0, "--download", remote, target, "--read-timeout", "10")
	requireLocal(t, target, string(data))

	// Seed a documented partial download so resumption does not depend on
	// killing a fast local transfer at just the right moment.
	info, err := a.Client.StatFile(t.Context(), remote)
	if err != nil {
		t.Fatal(err)
	}
	meta, err := json.Marshal(map[string]any{
		"version": 1, "agent": a.BaseURL, "path": remote, "size": info.Size,
		"modified_at": info.ModifiedAt, "verification": "sha256",
	})
	if err != nil {
		t.Fatal(err)
	}
	resumed := filepath.Join(dir, "resumed")
	const prefix = 65539
	writeLocal(t, resumed+".part", string(data[:prefix]))
	writeLocal(t, resumed+".part.json", string(meta))
	a.Kill()
	restart()
	check("download", "sha256", prefix, "--resume", "--download", remote, resumed)
	requireLocal(t, resumed, string(data))
	for _, suffix := range []string{".part", ".part.json"} {
		if _, err := os.Lstat(resumed + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("expected cleanup of %s: %v", suffix, err)
		}
	}

	// A complete but corrupt partial must not be published, even when
	// --resume omits the original verification flag.
	bad := filepath.Join(dir, "corrupt")
	writeLocal(t, bad+".part.json", string(meta))
	corrupt := bytes.Clone(data)
	corrupt[0] ^= 1
	writeLocal(t, bad+".part", string(corrupt))
	cmd := controller(t, "--resume", "--download", remote, bad)
	if out, err := cmd.Output(); err == nil || cmd.ProcessState.ExitCode() != 2 || len(out) != 0 {
		t.Fatalf("expected verification failure, got %q, %v", out, err)
	}
	requireLocal(t, bad+".part", string(corrupt))
	if _, err := os.Lstat(bad); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("published corrupt file: %v", err)
	}
	var state struct{ Mismatch bool }
	b, err := os.ReadFile(bad + ".part.json")
	if err != nil || json.Unmarshal(b, &state) != nil || !state.Mismatch {
		t.Fatalf("missing mismatch marker: %s, %v", b, err)
	}

	// Repeating a committed upload must also work on the new agent.
	check("upload", "sha256", 0, "--upload", source, remote)
	requireLocal(t, remote, string(data))
}
