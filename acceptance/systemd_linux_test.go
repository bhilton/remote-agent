package acceptance

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"

	"github.com/bhilton/remote-agent/client"
)

// TestSystemdLifecycle exercises the real unit on an explicitly selected Linux host.
func TestSystemdLifecycle(t *testing.T) {
	covers(t, "REL-4", "OPS-1", "PRIV-1", "SEC-8", "ADR 0040", "ADR 0048")
	if os.Getenv("REMOTE_AGENT_SYSTEMD") != "1" {
		t.Skip("requires Linux and REMOTE_AGENT_SYSTEMD=1")
	}
	for _, event := range []string{"restart", "stop-start", "kill-main"} {
		t.Run(event, func(t *testing.T) {
			hold := newGate(t)
			ready := filepath.Join(t.TempDir(), "ready")
			s := installTestService(t, filepath.Join(contractRoot, servicePath))
			a := s.start(t)
			request := rand.Text()
			p := startProcess(t, a, client.StartRequest{RequestID: request, Argv: steps("line:before", "mark:"+ready, "await:"+hold.path, "line:after")})
			running := waitRunning(t, a, p.ID)
			if running.State != client.StateRunning || running.PID <= 0 {
				t.Fatalf("expected running helper, got %+v", running)
			}
			awaitFile(t, ready)
			identity := s.workload(t, running.PID)
			before, err := a.Client.Agent(caseContext(t))
			if err != nil {
				t.Fatal(err)
			}
			next := s.replace(t, event, a.Listen)
			after, err := next.Client.Agent(caseContext(t))
			if err != nil {
				t.Fatal(err)
			}
			if before.DeveloperMode || after.DeveloperMode || before.BootID == "" || before.BootID != after.BootID || before.StartedAt.Equal(after.StartedAt) {
				t.Fatalf("expected a new TLS agent on the same boot, before %+v, after %+v", before, after)
			}
			got, err := next.Client.Process(caseContext(t), p.ID, client.ProcessOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if got.State != client.StateRunning || got.ID != p.ID || got.RequestID != request || got.PID != running.PID {
				t.Fatalf("lost running process %+v, got %+v", running, got)
			}
			if s.workload(t, got.PID) != identity {
				t.Fatal("runner or command replaced")
			}
			hold.open()
			requireExited(t, waitFinished(t, next, p.ID), 0)
			if out := readOutput(t, next, p.ID, client.Stdout, client.OutputOptions{}); out != "before\nafter\n" {
				t.Fatalf("captured output %q", out)
			}
		})
	}
}
