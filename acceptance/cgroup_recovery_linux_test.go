package acceptance

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

// TestCgroupRecovery observes recovery without polling the API. An inherited
// runner can disappear while the controller is between requests.
func TestCgroupRecovery(t *testing.T) {
	covers(t, "PROC-2", "PROC-5", "PROC-9", "PROC-11", "REL-4", "ADR 0052", "ADR 0053")
	if os.Getenv("REMOTE_AGENT_CGROUP") != "1" {
		t.Skip("requires delegated cgroup v2")
	}
	config := inConfigDir(t.TempDir())
	launch := func() *Agent {
		return startAgent(t, config, withSetting("processes", map[string]any{"containment": client.ContainmentCgroup, "max_age_seconds": 0}))
	}
	a := launch()
	requireDelegatedAgent(t, a)
	scratch := t.TempDir()
	sibling := startSibling(t, a)
	tree := newCgroupTree(t, a, "mixed")
	tree.request.RequestID = "recover"
	// Keep the holdout alive through the blocking checks and second runner loss.
	tree.request.GraceSeconds = client.Seconds(5)
	p := tree.start(t, a)
	a.Stop()
	b := launch()
	// A long grace must not hold up a second, locally reaped command.
	localPID := filepath.Join(scratch, "local")
	local := startProcess(t, b, client.StartRequest{
		ExpectedInstanceID: b.InstanceID,
		Argv:               steps("ignore:"+localPID+".asked", "ppid:"+localPID, "await:"+newGate(t).path),
		GraceSeconds:       client.Seconds(0),
	})
	awaitFile(t, localPID)
	requireCleanupReady(t, b, true)
	tree.requireLive(t)
	killRunner(t, tree.parent+".runner")
	holdout := tree.awaitHoldout(t)
	lost := waitFinished(t, b, p.ID)
	requireInterrupted(t, lost, client.InterruptRunnerLost)
	if lost.Cleanup != client.CleanupUnconfirmed {
		t.Fatalf("during grace: cleanup %q", lost.Cleanup)
	}
	requireErrorCode(t, b.Client.DeleteProcess(t.Context(), p.ID), http.StatusConflict, "cleanup_unconfirmed")
	requireRepeat(t, b, tree.request, p.ID)
	requireCleanupReady(t, b, false)
	stale := client.StartRequest{ExpectedInstanceID: a.InstanceID, Argv: steps("exit:0")}
	_, _, err := b.Client.StartProcess(t.Context(), stale, client.ProcessOptions{})
	requireErrorCode(t, err, http.StatusConflict, "agent_instance_changed")
	fresh := client.StartRequest{ExpectedInstanceID: b.InstanceID, RequestID: "after-drain", Argv: steps("exit:0")}
	for _, request := range []client.StartRequest{fresh, {ExpectedInstanceID: b.InstanceID, Argv: fresh.Argv}} {
		_, _, err := b.Client.StartProcess(t.Context(), request, client.ProcessOptions{})
		requireErrorCode(t, err, http.StatusServiceUnavailable, "cleanup_unconfirmed")
	}
	requireRetainedConflict(t, b, tree.request.RequestID)
	killRunner(t, localPID)
	requireInterrupted(t, waitFinished(t, b, local.ID), client.InterruptRunnerLost)
	awaitReclaimed(t, b, local.ID)
	requireSignalMark(t, localPID, false)
	if !running(t, holdout) {
		t.Fatal("ignored grace period")
	}
	b.Stop()
	c := launch()
	awaitReclaimed(t, c, p.ID)
	requireCleanupReady(t, c, true)
	fresh.ExpectedInstanceID = c.InstanceID
	requireExited(t, waitFinished(t, c, startProcess(t, c, fresh).ID), 0)
	tree.checkChildren(t, true, false)
	requireSignalMark(t, tree.parent, true)
	sibling.requireLive(t)
	c.Stop()
	c = launch()
	final := waitFinished(t, c, p.ID)
	requireInterrupted(t, final, client.InterruptRunnerLost)
	if final.Cleanup != client.CleanupConfirmed {
		t.Fatalf("after reclamation and restart: cleanup %q", final.Cleanup)
	}
	if err := c.Client.DeleteProcess(t.Context(), p.ID); err != nil {
		t.Fatal(err)
	}
	sibling.finish(t, c)
}

func awaitReclaimed(t *testing.T, a *Agent, id string) {
	t.Helper()
	owner := filepath.Join(a.StateDir, "cgroups", id+".json")
	w := observe(caseContext(t), time.Now(), *helperLimit, 8*time.Second)
	defer w.cancel()
	for w.next() {
		if _, err := os.Stat(owner); os.IsNotExist(err) && !w.expired() {
			return
		}
	}
	t.Fatalf("recovery did not reclaim %s (%s)", id, w)
}

// TestCgroupReplacedLock keeps a live runner's tree safe when a different
// file occupies the lock path. Only the original descriptor proves liveness.
func TestCgroupReplacedLock(t *testing.T) {
	covers(t, "PROC-2", "REL-4", "ADR 0052")
	if os.Getenv("REMOTE_AGENT_CGROUP") != "1" {
		t.Skip("requires delegated cgroup v2")
	}
	config := inConfigDir(t.TempDir())
	a := startAgent(t, config, withSetting("processes", map[string]any{"containment": client.ContainmentCgroup}))
	requireDelegatedAgent(t, a)
	hold := newGate(t)
	pid := filepath.Join(t.TempDir(), "pid")
	p := startProcess(t, a, client.StartRequest{ExpectedInstanceID: a.InstanceID, Argv: steps("ppid:"+pid, "await:"+hold.path), GraceSeconds: client.Seconds(0)})
	awaitFile(t, pid)
	a.Stop()
	dir := filepath.Join(a.StateDir, "processes", p.ID)
	lock := filepath.Join(dir, "runner.lock")
	if err := os.Rename(lock, lock+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lock, nil, 0600); err != nil {
		t.Fatal(err)
	}
	// Selecting process groups for new work cannot bypass an old owner.
	b := startAgent(t, config, withSetting("processes", map[string]any{"containment": client.ContainmentProcessGroup}))
	requireCleanupReady(t, b, false)
	_, _, err := b.Client.StartProcess(t.Context(), client.StartRequest{ExpectedInstanceID: b.InstanceID, Argv: steps("exit:0")}, client.ProcessOptions{})
	requireErrorCode(t, err, http.StatusServiceUnavailable, "cleanup_unconfirmed")
	if _, err := os.Stat(filepath.Join(dir, "verdict.json")); !os.IsNotExist(err) {
		t.Fatalf("replacement lock allowed a verdict on live work: %v", err)
	}
	if err := os.Rename(lock+".saved", lock); err != nil {
		t.Fatal(err)
	}
	requireCleanupReady(t, b, true)
	hold.open()
	requireExited(t, waitFinished(t, b, p.ID), 0)
	awaitReclaimed(t, b, p.ID)
}

func requireCleanupReady(t *testing.T, a *Agent, want bool) *client.AgentInfo {
	t.Helper()
	info, err := a.Client.Agent(t.Context())
	if err != nil || info.ProcessCleanupReady != want {
		t.Fatalf("want cleanup ready %t, got %+v, error %v", want, info, err)
	}
	return info
}

// TestCgroupConcurrentAdmission overlaps readiness and withdrawal with
// healthy runners publishing ownership, exiting and removing empty groups.
// A group can disappear between opening it and reading cgroup.events.
func TestCgroupConcurrentAdmission(t *testing.T) {
	covers(t, "PROC-2", "PROC-11", "OPS-8", "ADR 0052")
	if os.Getenv("REMOTE_AGENT_CGROUP") != "1" {
		t.Skip("requires delegated cgroup v2")
	}
	a := startAgent(t, withSetting("processes", map[string]any{"containment": client.ContainmentCgroup}))
	requireDelegatedAgent(t, a)
	for range 8 {
		t.Run("controller", func(t *testing.T) {
			t.Parallel()
			for i := range 25 {
				p, created, err := a.Client.StartProcess(t.Context(), client.StartRequest{ExpectedInstanceID: a.InstanceID, Argv: steps("exit:0")}, client.ProcessOptions{Wait: true})
				if err != nil || !created {
					t.Fatalf("fresh start created %t, error %v", created, err)
				}
				requireExited(t, p, 0)
				requireCleanupReady(t, a, true)
				if i%2 == 0 {
					if err := a.Client.DeleteProcess(t.Context(), p.ID); err != nil {
						t.Fatal(err)
					}
				}
			}
		})
	}
}
