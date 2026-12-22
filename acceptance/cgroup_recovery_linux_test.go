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
	covers(t, "PROC-2", "PROC-5", "PROC-9", "PROC-11", "REL-4", "ADR 0052")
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
	pid, asked := filepath.Join(scratch, "pid"), filepath.Join(scratch, "asked")
	address, sibling := filepath.Join(scratch, "address"), filepath.Join(scratch, "sibling")
	hold := newGate(t)
	other := startProcess(t, a, client.StartRequest{Argv: steps("listen:"+sibling, "await:"+hold.path)})
	awaitFile(t, sibling)
	req := client.StartRequest{
		RequestID:        "recover",
		Argv:             steps("spawn:ignore:"+asked+"|listen:"+address+"|await:"+hold.path, "await:"+address, "ppid:"+pid, "await:"+hold.path),
		GraceSeconds:     client.Seconds(5),
		LeftoverChildren: client.LeftoverKeep,
	}
	p := startProcess(t, a, req)
	awaitFile(t, pid)
	if p.Cleanup != "" {
		t.Fatalf("unfinished process reports cleanup %q", p.Cleanup)
	}
	a.Stop()
	b := launch()
	// A long grace must not hold up a second, locally reaped command.
	localPID := filepath.Join(scratch, "local")
	unexpected := filepath.Join(scratch, "unexpected")
	local := startProcess(t, b, client.StartRequest{
		Argv:         steps("ignore:"+unexpected, "ppid:"+localPID, "await:"+hold.path),
		GraceSeconds: client.Seconds(0),
	})
	awaitFile(t, localPID)
	requireCleanupReady(t, b, true)
	killRunner(t, pid)
	w := observe(caseContext(t), time.Now(), *helperLimit, 5*time.Second)
	defer w.cancel()
	for w.next() && !exists(asked) {
	}
	if w.expired() {
		t.Fatalf("abandoned child did not receive SIGTERM without a client read (%s)", w)
	}
	lost := waitFinished(t, b, p.ID)
	requireInterrupted(t, lost, client.InterruptRunnerLost)
	if lost.Cleanup != client.CleanupUnconfirmed {
		t.Fatalf("during grace: cleanup %q", lost.Cleanup)
	}
	requireErrorCode(t, b.Client.DeleteProcess(t.Context(), p.ID), http.StatusConflict, "cleanup_unconfirmed")
	requireRepeat(t, b, req, p.ID)
	requireCleanupReady(t, b, false)
	fresh := client.StartRequest{RequestID: "after-drain", Argv: steps("exit:0")}
	for _, request := range []client.StartRequest{fresh, {Argv: fresh.Argv}} {
		_, _, err := b.Client.StartProcess(t.Context(), request, client.ProcessOptions{})
		requireErrorCode(t, err, http.StatusServiceUnavailable, "cleanup_unconfirmed")
	}
	requireRetainedConflict(t, b, req.RequestID)
	killRunner(t, localPID)
	requireInterrupted(t, waitFinished(t, b, local.ID), client.InterruptRunnerLost)
	awaitReclaimed(t, b, local.ID)
	if _, err := os.Stat(unexpected); !os.IsNotExist(err) {
		t.Fatalf("zero grace should skip SIGTERM, marker stat: %v", err)
	}
	if !running(t, address) {
		t.Fatal("ignored grace period")
	}
	b.Stop()
	c := launch()
	awaitReclaimed(t, c, p.ID)
	requireCleanupReady(t, c, true)
	requireExited(t, waitFinished(t, c, startProcess(t, c, fresh).ID), 0)
	if running(t, address) || !running(t, sibling) {
		t.Fatal("expected only the healthy sibling to survive")
	}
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
	hold.open()
	requireExited(t, waitFinished(t, c, other.ID), 0)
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
	p := startProcess(t, a, client.StartRequest{Argv: steps("ppid:"+pid, "await:"+hold.path), GraceSeconds: client.Seconds(0)})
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
	_, _, err := b.Client.StartProcess(t.Context(), client.StartRequest{Argv: steps("exit:0")}, client.ProcessOptions{})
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

func requireCleanupReady(t *testing.T, a *Agent, want bool) {
	t.Helper()
	info, err := a.Client.Agent(t.Context())
	if err != nil || info.ProcessCleanupReady != want {
		t.Fatalf("want cleanup ready %t, got %+v, error %v", want, info, err)
	}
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
				p, created, err := a.Client.StartProcess(t.Context(), client.StartRequest{Argv: steps("exit:0")}, client.ProcessOptions{Wait: true})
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
