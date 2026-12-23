package acceptance

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

// TestCgroupRetention checks the handoff to the agent before history disappears.
func TestCgroupRetention(t *testing.T) {
	covers(t, "PROC-11", "REL-4", "OPS-6", "OPS-8", "ADR 0052", "ADR 0053")
	if os.Getenv("REMOTE_AGENT_CGROUP") != "1" {
		t.Skip("requires delegated cgroup v2")
	}
	config := inConfigDir(t.TempDir())
	a := startAgent(t, config, withSetting("processes", map[string]any{"containment": client.ContainmentCgroup, "max_age_seconds": 0}))
	requireDelegatedAgent(t, a)
	tree := newCgroupTree(t, a, "retained")
	p := tree.start(t, a)
	req := tree.request
	path := filepath.Join(a.StateDir, "cgroups", p.ID+".json")
	check := func(want string) string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var record struct {
			ID     string `json:"process_id"`
			State  string `json:"state"`
			Parent string `json:"parent"`
		}
		if err := json.Unmarshal(data, &record); err != nil || record.ID != p.ID || record.State != want {
			t.Fatalf("want %s ownership for %s, got %s (%v)", want, p.ID, data, err)
		}
		return filepath.Join(record.Parent, "command-"+p.ID)
	}
	group := check("managed")
	instance := requireCleanupReady(t, a, true).InstanceID
	// Lose access to the owner before ordinary exit. Neither removal nor
	// request ID reuse is safe until the handoff can be completed.
	if err := os.Rename(path, path+".hidden"); err != nil {
		t.Fatal(err)
	}
	if got := requireCleanupReady(t, a, false).InstanceID; got != instance {
		t.Fatalf("instance ID changed from %q to %q when cleanup became unavailable", instance, got)
	}
	tree.exit.open()
	finished := waitFinished(t, a, p.ID)
	requireExited(t, finished, 4)
	if finished.Cleanup != client.CleanupUnconfirmed {
		t.Errorf("wait with hidden ownership returned cleanup %q, want unconfirmed", finished.Cleanup)
	}
	if finished.Stop != nil || finished.LeftoverChildrenStopped != 0 {
		t.Fatalf("retained command stop %+v, stopped %d children", finished.Stop, finished.LeftoverChildrenStopped)
	}
	tree.requireChildren(t)
	requireErrorCode(t, a.Client.DeleteProcess(t.Context(), p.ID), http.StatusConflict, "cleanup_unconfirmed")
	requireRepeat(t, a, req, p.ID)
	a.Stop()
	if err := os.Rename(path+".hidden", path); err != nil {
		t.Fatal(err)
	}
	// The replacement uses process groups and has age expiry disabled.
	replace := func() *Agent {
		return startAgent(t, config, withSetting("processes", map[string]any{"max_age_seconds": 0}))
	}
	b := replace()
	check("released")
	tree.requireChildren(t)
	requireCleanupReady(t, b, true)
	if got := waitFinished(t, b, p.ID).Cleanup; got != client.CleanupReleased {
		t.Fatalf("after handoff: cleanup %q", got)
	}
	repeat, created, err := b.Client.StartProcess(t.Context(), req, client.ProcessOptions{})
	if err != nil || created || repeat.ID != p.ID || repeat.Cleanup != client.CleanupReleased {
		t.Fatalf("repeat after release: %+v, created %v, err %v", repeat, created, err)
	}
	listed, err := b.Client.Processes(t.Context(), client.ProcessFilter{})
	if err != nil || len(listed) != 1 || listed[0].Cleanup != client.CleanupReleased {
		t.Fatalf("list after release: %+v, err %v", listed, err)
	}
	stopped, _, err := b.Client.StopProcess(t.Context(), p.ID)
	if err != nil || stopped.Cleanup != client.CleanupReleased {
		t.Fatalf("late stop after release: %+v, err %v", stopped, err)
	}
	if err := b.Client.DeleteProcess(t.Context(), p.ID); err != nil {
		t.Fatal(err)
	}
	requireUnknown(t, b, p.ID)
	other := startProcess(t, b, client.StartRequest{ExpectedInstanceID: b.InstanceID, RequestID: req.RequestID, Argv: steps("exit:0")})
	plain := waitFinished(t, b, other.ID)
	requireExited(t, plain, 0)
	if plain.Cleanup != "" {
		t.Fatalf("process group reported cleanup %q", plain.Cleanup)
	}
	tree.requireChildren(t)
	b.Stop()
	c := replace()
	check("released")
	tree.requireChildren(t)
	tree.release.open()
	for _, child := range tree.children {
		awaitFile(t, child.path+".done")
	}
	// The helper can close its listener before the kernel reports drain.
	// Wait for the group itself so startup can collect it on the first pass.
	w := observe(caseContext(t), time.Now(), *helperLimit, 5*time.Second)
	defer w.cancel()
	for w.next() {
		data, err := os.ReadFile(filepath.Join(group, "cgroup.events"))
		if os.IsNotExist(err) || bytes.Contains(data, []byte("populated 0\n")) {
			break
		}
		if err != nil {
			t.Fatalf("waiting for group to empty: %s (%v)", data, err)
		}
	}
	if w.expired() {
		t.Fatalf("retained group did not empty (%s)", w)
	}
	tree.checkChildren(t, false, true)
	c.Stop()
	replace()
	for _, name := range []string{path, group} {
		if _, err := os.Stat(name); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be reclaimed, got %v", name, err)
		}
	}
}

// A passing process-group run cannot qualify delegated containment.
func requireDelegatedAgent(t *testing.T, a *Agent) {
	t.Helper()
	info, err := a.Client.Agent(t.Context())
	if err != nil || !readyForWork(info, client.ContainmentCgroup) ||
		info.Elevated == nil || *info.Elevated != (os.Geteuid() == 0) {
		// The availability flag omits the startup probe's failure reason.
		t.Fatalf("expected a ready cgroup agent running as the test account: %+v (%v)\n%s", info, err, a.Stderr())
	}
}
