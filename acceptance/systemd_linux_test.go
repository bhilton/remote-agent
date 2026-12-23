package acceptance

import (
	"crypto/rand"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

// TestSystemdLifecycle exercises the real unit on an explicitly selected Linux host.
func TestSystemdLifecycle(t *testing.T) {
	covers(t, "PROC-2", "REL-4", "OPS-1", "PRIV-1", "SEC-8", "ADR 0040", "ADR 0048", "ADR 0051")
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
			request := rand.Text()
			p := startProcess(t, a, client.StartRequest{RequestID: request, Cwd: s.work, Argv: helperSteps(s.helper, *helperLimit, "line:before", "await:"+s.hold, "line:after")})
			running := waitRunning(t, a, p.ID)
			if running.State != client.StateRunning || running.PID <= 0 {
				t.Fatalf("expected running helper, got %+v", running)
			}
			awaitServiceOutput(t, a, p.ID)
			identity := s.workload(t, running.PID, p.ID)
			before, err := a.Client.Agent(caseContext(t))
			if err != nil {
				t.Fatal(err)
			}
			checkWorkload := func() {
				if s.workload(t, running.PID, p.ID) != identity {
					t.Fatal("runner or command replaced")
				}
			}
			next := s.replace(t, event, a.Listen, checkWorkload)
			after, err := next.Client.Agent(caseContext(t))
			if err != nil {
				t.Fatal(err)
			}
			if before.DeveloperMode || after.DeveloperMode || before.BootID == "" || before.BootID != after.BootID {
				t.Fatalf("expected a new TLS agent on the same boot, before %+v, after %+v", before, after)
			}
			got, err := next.Client.Process(caseContext(t), p.ID, client.ProcessOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if got.State != client.StateRunning || got.ID != p.ID || got.RequestID != request || got.PID != running.PID {
				t.Fatalf("lost running process %+v, got %+v", running, got)
			}
			checkWorkload()
			if err := releaseServiceGate(s.hold); err != nil {
				t.Fatal(err)
			}
			requireExited(t, waitFinished(t, next, p.ID), 0)
			if out := readOutput(t, next, p.ID, client.Stdout, client.OutputOptions{}); out != "before\nafter\n" {
				t.Fatalf("captured output %q", out)
			}
			s.requireDrained(t, next.Listen.PID)
		})
	}
}

func awaitServiceOutput(t *testing.T, a *Agent, id string) {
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
		if string(data) == "before\n" && !w.expired() {
			return
		}
	}
	t.Fatalf("waiting for process %s to write before replacement (%s)", id, w)
}

func servicePlacementFailure(t *testing.T) {
	s := installTestService(t, serviceAccount{})
	a := s.start(t)
	marker := filepath.Join(t.TempDir(), "ran")
	req := client.StartRequest{RequestID: rand.Text(), Argv: steps("mark:"+marker, "exit:0")}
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
