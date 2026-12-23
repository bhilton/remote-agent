package acceptance

import (
	"crypto/rand"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

// TestSystemdLifecycle exercises the real unit on an explicitly selected Linux host.
func TestSystemdLifecycle(t *testing.T) {
	covers(t, "PROC-2", "PROC-3", "PROC-5", "REL-4", "OPS-1", "OPS-8", "PRIV-1", "SEC-8",
		"ADR 0040", "ADR 0048", "ADR 0051", "ADR 0052")
	if os.Getenv("REMOTE_AGENT_SYSTEMD") != "1" {
		t.Skip("requires Linux and REMOTE_AGENT_SYSTEMD=1")
	}
	t.Run("placement-failure", servicePlacementFailure)
	serviceEvents(t, serviceAccount{})
	t.Run("ordinary", func(t *testing.T) { serviceEvents(t, ordinaryAccount(t)) })
}

func serviceEvents(t *testing.T, account serviceAccount) {
	for _, event := range []string{"restart", "stop-start", "kill-main"} {
		t.Run(event, func(t *testing.T) {
			s := installTestService(t, account)
			a := s.start(t)
			mixed := event == "kill-main"
			tree := s.startCommand(t, a, "parent", mixed)
			awaitServiceOutput(t, a, tree.id, "before\n")
			tree.requireLive(t)
			before, err := a.Client.Agent(caseContext(t))
			if err != nil {
				t.Fatal(err)
			}
			next := s.replace(t, event, a.Listen, func() { tree.requireLive(t) })
			after, err := next.Client.Agent(caseContext(t))
			if err != nil {
				t.Fatal(err)
			}
			if before.DeveloperMode || after.DeveloperMode || before.BootID == "" || before.BootID != after.BootID {
				t.Fatalf("expected a new TLS agent on the same boot, before %+v, after %+v", before, after)
			}
			tree.requireLive(t)
			if !t.Run("replay", func(t *testing.T) {
				tree.requireRunning(t, next)
				requireRepeat(t, next, tree.request, tree.id)
				conflict := tree.request
				conflict.Argv = helperSteps(s.helper, *helperLimit, "exit:1")
				_, _, err := next.Client.StartProcess(caseContext(t), conflict, client.ProcessOptions{})
				requireErrorCode(t, err, http.StatusConflict, "request_id_reused")
				s.requireMark(t, "runs")
			}) {
				return
			}
			if err := releaseServiceGate(filepath.Join(s.work, "release")); err != nil {
				t.Fatal(err)
			}
			awaitServiceOutput(t, next, tree.id, "before\nafter\n")
			if !t.Run("sibling", func(t *testing.T) {
				requireCleanupReady(t, next, true)
				b := s.startCommand(t, next, "sibling", false)
				if b.id == tree.id || b.runner.pid == tree.runner.pid {
					t.Fatal("sibling shares command or runner")
				}
				tree.requireLive(t)
				b.stop(t, next)
				tree.requireRunning(t, next)
				tree.requireLive(t)
			}) {
				return
			}
			for name, child := range tree.children {
				if !t.Run(name, func(t *testing.T) {
					tree.checkProcess(t, child, "/command-"+tree.id, false)
				}) {
					return
				}
			}
			t.Run("stop", func(t *testing.T) {
				tree.stop(t, next)
				if out := readOutput(t, next, tree.id, client.Stdout, client.OutputOptions{}); out != "before\nafter\n" {
					t.Fatalf("captured output %q", out)
				}
				fresh := startProcess(t, next, client.StartRequest{ExpectedInstanceID: next.InstanceID, Cwd: s.work, Argv: helperSteps(s.helper, *helperLimit, "exit:0")})
				requireExited(t, waitFinished(t, next, fresh.ID), 0)
				s.requireDrained(t, next.Listen.PID)
				s.requireMark(t, "runs")
			})
		})
	}
}

func (tree *serviceTree) requireRunning(t *testing.T, a *Agent) {
	got, err := a.Client.Process(caseContext(t), tree.id, client.ProcessOptions{})
	if err != nil || got.State != client.StateRunning || got.ID != tree.id || got.RequestID != tree.request.RequestID || got.PID != tree.command.pid || got.Stop != nil {
		t.Fatalf("lost running process %s PID %d, got %+v (%v)", tree.id, tree.command.pid, got, err)
	}
}

func awaitServiceOutput(t *testing.T, a *Agent, id, want string) {
	w := observe(caseContext(t), time.Now(), *processLimit, processTimeout)
	defer w.cancel()
	for w.next() {
		reader, err := a.Client.ProcessOutput(w.ctx, id, client.Stdout, client.OutputOptions{})
		if err != nil {
			t.Fatalf("opening stdout of process %s (%s): %v", id, w, err)
		}
		data, err := io.ReadAll(reader)
		reader.Close()
		if err != nil {
			t.Fatalf("reading stdout of process %s (%s): %v", id, w, err)
		}
		if string(data) == want && !w.expired() {
			return
		}
	}
	t.Fatalf("waiting for process %s to write %q (%s)", id, want, w)
}

func servicePlacementFailure(t *testing.T) {
	s := installTestService(t, serviceAccount{})
	a := s.start(t)
	marker := filepath.Join(t.TempDir(), "ran")
	req := client.StartRequest{ExpectedInstanceID: a.InstanceID, RequestID: rand.Text(), Argv: steps("mark:"+marker, "exit:0")}
	failed := startWithoutSubgroups(t, s, a, req)
	if failed.Outcome != client.OutcomeStartFailed || !strings.Contains(failed.Detail, "cgroup") {
		t.Fatalf("expected placement failure, got %+v", failed)
	}
	// Repair cannot release a request ID reserved before placement failed.
	repeat, created, err := a.Client.StartProcess(caseContext(t), req, client.ProcessOptions{})
	if err != nil || created || repeat.ID != failed.ID || repeat.Outcome != failed.Outcome || repeat.Detail != failed.Detail {
		t.Fatalf("expected original failure %+v, got %+v (created %t, error %v)", failed, repeat, created, err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("expected absent command marker, stat error %v", err)
	}
	s.requireDrained(t, a.Listen.PID)
}

func startWithoutSubgroups(t *testing.T, s *testService, a *Agent, req client.StartRequest) *client.Process {
	t.Helper()
	// Deny creation only below this case's fresh service after its probe
	// succeeded. Restore through the same open control file before replay.
	path := filepath.Join("/sys/fs/cgroup/system.slice", s.name, "cgroup.max.descendants")
	previous, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteAt([]byte("0"), 0); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := f.WriteAt(previous, 0); err != nil {
			t.Fatalf("restoring descendant limit: %v", err)
		}
	}()
	p := startProcess(t, a, req)
	return waitFinished(t, a, p.ID)
}
