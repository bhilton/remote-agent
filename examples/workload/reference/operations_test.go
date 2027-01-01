package main_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWorkloadAdmission(t *testing.T) {
	bin := build(t)
	t.Run("requires readiness", func(t *testing.T) {
		root := t.TempDir()
		digest := fmt.Sprintf("%x", sha256.Sum256(nil))
		cmd := exec.Command(bin, "run", "--workspace", root, "--attempt", "trial", "--sha256", digest, "--timeout", "30s")
		if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "ready.json") {
			t.Fatalf("expected readiness failure: %v %s", err, out)
		}
		if _, err := os.Stat(filepath.Join(root, "operations")); !os.IsNotExist(err) {
			t.Fatal("premature run", err)
		}
	})
	for _, id := range []string{"A", "-probe", "--help"} {
		t.Run("reserves "+id, func(t *testing.T) {
			root := t.TempDir()
			if err := os.Mkdir(filepath.Join(root, id), 0700); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(bin, "exec", "--results", root, "--id="+id, "--mode", "duration", "--limit-ms", "500", "--", bin, "--help")
			if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), filepath.Join(root, id)) {
				t.Fatalf("expected exclusive creation failure: %v %s", err, out)
			}
		})
	}
}

// TestPreparedOperations exercises the real publisher output on a disposable target.
func TestPreparedOperations(t *testing.T) {
	source := os.Getenv("WORKLOAD_SAMPLE")
	if source == "" {
		t.Skip("set WORKLOAD_SAMPLE to build_sample.py's output directory")
	}
	bin := build(t)
	manifest, err := os.ReadFile(filepath.Join(source, "workload.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	workspace := filepath.Join(t.TempDir(), "sample work")
	pins := []string{"--workspace", workspace, "--attempt", "sample", "--sha256", fmt.Sprintf("%x", sha256.Sum256(manifest)), "--timeout", "60s"}
	server := httptest.NewServer(http.FileServer(http.Dir(source)))
	defer server.Close()
	invoke := func(phase string, args ...string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 75*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, append(append([]string{phase}, pins...), args...)...)
		cmd.Dir = t.TempDir()
		cmd.WaitDelay = 5 * time.Second
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v %s", phase, err, out)
		}
	}
	invoke("prepare", "--manifest", server.URL+"/workload.yaml")
	server.Close()
	invoke("run")
	root := filepath.Join(workspace, "operations")
	for id, reason := range map[string]string{"A": "duration", "B": "exit", "C": "exit"} {
		b, err := os.ReadFile(filepath.Join(root, id, "result.json"))
		var record struct {
			ID, Reason, Cleanup string
			Forced              bool
			Code                *int `json:"exit_code"`
		}
		if err != nil || json.Unmarshal(b, &record) != nil || record.ID != id || record.Reason != reason || record.Cleanup != "confirmed" {
			t.Fatalf("%s: %v %s", id, err, b)
		}
		if id == "A" && !record.Forced || id != "A" && (record.Forced || record.Code == nil || *record.Code != 0) {
			t.Fatalf("unexpected stop for %s: %s", id, b)
		}
	}
	token, err := os.ReadFile(filepath.Join(root, "challenge"))
	if err != nil || len(token) == 0 {
		t.Fatal("missing challenge", err)
	}
	for _, role := range []string{"toolB", "childB"} {
		reply, err := os.ReadFile(filepath.Join(root, role+".reply"))
		if err != nil || !bytes.Equal(token, reply) {
			t.Fatalf("no fresh reply from %s: %v", role, err)
		}
		if _, err := os.Stat(filepath.Join(root, role+".term")); !os.IsNotExist(err) {
			t.Fatalf("unexpected stop of %s", role)
		}
	}
}
