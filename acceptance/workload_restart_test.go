//go:build !acceptance_bundle

package acceptance

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func runWorkloadRestart(t *testing.T, python string) {
	root := t.TempDir()
	s := provision(t)
	cfg := s.config(t)
	settings := append(s.settings(), portableContainment)
	a := startWithCredentials(t, cfg, settings...)

	// Leave time after the 60-second command deadline for Python to reconcile
	// the outcome, collect evidence and report a failed callback.
	ctx, cancel := context.WithTimeout(caseContext(t), 2*time.Minute)
	defer cancel()
	args := append([]string{"-E", "-s", "installed_restart.py", a.BaseURL, s.dir, root}, steps()...)
	cmd := exec.CommandContext(ctx, python, args...)
	cmd.Dir = filepath.Join("..", "examples", "workload")
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var waitErr error
	go func() { waitErr = cmd.Wait(); close(done) }()
	offline := &gate{t: t, path: filepath.Join(root, "offline")}
	defer func() {
		cancel()
		<-done
		if !t.Failed() {
			return
		}
		t.Logf("restart controller: %v\n%s", waitErr, &output)
		// Only after the observer is gone can cleanup release a stranded
		// helper without supplying evidence to the recovery check.
		offline.open()
		finish := gate{t: t, path: filepath.Join(root, "finish")}
		finish.open()
		// Opening both gates doesn't close the helper's event file.
		// Wait for its runner before Windows removes the temporary tree.
		if !exists(filepath.Join(root, "runs")) {
			return
		}
		processes := filepath.Join(a.StateDir, "processes")
		entries, err := os.ReadDir(processes)
		if err != nil || len(entries) != 1 {
			t.Errorf("expected one process in %s, got %v (%v)", processes, entries, err)
			return
		}
		// The case deadline may be what interrupted the controller.
		cleanup, stop := cleanupContext(t)
		defer stop()
		waitForRunnerRelease(t, cleanup, filepath.Join(processes, entries[0].Name()))
	}()

	await := func(name string) {
		t.Helper()
		for !exists(filepath.Join(root, name)) {
			select {
			case <-done:
				t.Fatalf("restart controller exited before %s", name)
			case <-ctx.Done():
				t.Fatalf("waiting for %s: %v", name, ctx.Err())
			case <-time.After(pollInterval):
			}
		}
	}
	await("observing")
	a.Kill()
	if t.Failed() {
		t.FailNow()
	}
	offline.open()
	if t.Failed() {
		t.FailNow()
	}
	await("written")
	b := startWithCredentials(t, cfg, append(settings, withSetting("listen", a.Listen.Address))...)
	if b.BaseURL != a.BaseURL || b.StateDir != a.StateDir || b.InstanceID == a.InstanceID {
		t.Fatalf("unexpected replacement %s %s %s -> %s %s %s", a.BaseURL, a.StateDir, a.InstanceID, b.BaseURL, b.StateDir, b.InstanceID)
	}
	<-done
	if waitErr != nil {
		t.Fatal("restart controller failed")
	}
	// A final snapshot alone cannot rule out a second execution.
	runs, err := os.ReadFile(filepath.Join(root, "runs"))
	if err != nil || string(runs) != "run\n" {
		t.Fatalf("expected one execution, got %q (%v)", runs, err)
	}
}
