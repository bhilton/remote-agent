package acceptance

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

// TestIndependentRecovery checks that rescue can retrieve evidence and run
// fresh commands despite a damaged normal index, but must enforce its own.
func TestIndependentRecovery(t *testing.T) {
	covers(t, "PROC-2", "REL-4", "PLAT-4", "OPS-4", "SEC-5", "ADR 0027", "ADR 0053")
	// Keep the case serial because each replacement reuses the same port.
	s := provision(t)
	cfg := s.config(t)
	address := "127.0.0.1:0"
	start := func(mode string, complete bool) *Agent {
		t.Helper()
		opts := append(s.settings(), portableContainment, withSetting("listen", address),
			withSetting("boot_mode", mode), withSetting("state_dir", mode))
		a := startWithCredentials(t, cfg, opts...)
		info := inspectTransition(t, a, s.agent, mode)
		if info.RequestIndexComplete != complete {
			t.Fatalf("%s: request_index_complete=%t, want %t", mode, info.RequestIndexComplete, complete)
		}
		return a
	}

	marks := t.TempDir()
	normal := start(client.BootModeNormal, true)
	address = normal.Listen.Address
	mark := filepath.Join(marks, "normal")
	request := client.StartRequest{RequestID: "normal", ExpectedInstanceID: normal.InstanceID,
		Argv: steps("mark:"+mark, "out:evidence", "exit:0")}
	original := startProcess(t, normal, request)
	requireExited(t, waitFinished(t, normal, original.ID), 0)
	normal.Stop()
	dir := filepath.Join(normal.StateDir, "processes", original.ID)
	record := filepath.Join(dir, "request.json")
	saved, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}

	damage := func(mode, path string) {
		t.Helper()
		waitForRunnerRelease(t, caseContext(t), filepath.Dir(path))
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		degraded := start(mode, false)
		probe := client.StartRequest{RequestID: "probe-" + mode, ExpectedInstanceID: degraded.InstanceID,
			Argv: steps("mark:"+mark, "exit:0")}
		_, _, err := degraded.Client.StartProcess(t.Context(), probe, client.ProcessOptions{})
		requireErrorCode(t, err, http.StatusServiceUnavailable, "request_index_incomplete")
		degraded.Stop()
	}
	damage(client.BootModeNormal, record)
	log := filepath.Join(normal.StateDir, "agent", "log", "agent-000002.log")
	lines, err := os.ReadFile(log)
	if err != nil || len(lines) == 0 {
		t.Fatalf("expected nonempty degraded agent log %s (%v)", log, err)
	}
	output := filepath.Join(dir, "stdout.log")
	requireLocal(t, output, "evidence")
	requireLocal(t, mark, "run\n")

	rescue := start(client.BootModeRecovery, true)
	if rescue.BaseURL != normal.BaseURL || rescue.StateDir == normal.StateDir {
		t.Fatalf("expected recovery at %s with independent state, got %s using %s", normal.BaseURL, rescue.BaseURL, rescue.StateDir)
	}
	requireInstanceRefusal(t, rescue, request)
	requireNoProcessRecords(t, rescue)
	for path, want := range map[string]string{output: "evidence", log: string(lines)} {
		if download(t, rescue, path, 0) != want {
			t.Fatalf("recovery returned different evidence for %s", path)
		}
	}

	rescueMark := filepath.Join(marks, "recovery")
	fresh := client.StartRequest{RequestID: "recovery", ExpectedInstanceID: rescue.InstanceID,
		Argv: steps("mark:"+rescueMark, "exit:0")}
	work := startProcess(t, rescue, fresh)
	requireExited(t, waitFinished(t, rescue, work.ID), 0)
	requireTransitionProcesses(t, rescue, map[string]string{fresh.RequestID: work.ID})
	rescue.Stop()
	damage(client.BootModeRecovery, filepath.Join(rescue.StateDir, "processes", work.ID, "request.json"))

	// Only the trusted copy repairs the original state. Reconcile by
	// reading its process history without submitting the command again.
	if _, err := os.Lstat(record); !os.IsNotExist(err) {
		t.Fatalf("expected missing normal request %s, got %v", record, err)
	}
	requireLocal(t, log, string(lines))
	requireLocal(t, output, "evidence")
	writeLocal(t, record, string(saved))
	repaired := start(client.BootModeNormal, true)
	requireTransitionProcesses(t, repaired, map[string]string{request.RequestID: original.ID})
	requireLocal(t, mark, "run\n")
	requireLocal(t, rescueMark, "run\n")
}

// A finished result can appear before the runner releases its lock.
// Stopping the serving agent alone cannot establish an exclusive handoff.
func waitForRunnerRelease(t *testing.T, ctx context.Context, dir string) {
	t.Helper()
	file, err := os.OpenFile(filepath.Join(dir, "runner.lock"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	w := observe(ctx, time.Now(), *processLimit, processTimeout)
	defer w.cancel()
	for w.next() {
		free, err := probeRunnerLock(file)
		if err != nil {
			t.Fatal(err)
		}
		if free && !w.expired() {
			return
		}
	}
	t.Fatalf("runner did not release lock in %s (%s)", dir, w)
}
