package acceptance

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

// TestCgroupLifecycle exercises the controller with unrelated work running
// alongside the command whose descendants need cleanup.
func TestCgroupLifecycle(t *testing.T) {
	covers(t, "PROC-2", "PROC-5", "PROC-6", "PROC-9", "PROC-11", "REL-4", "OPS-8", "ADR 0051", "ADR 0052")
	if os.Getenv("REMOTE_AGENT_CGROUP") != "1" {
		t.Skip("requires delegated cgroup v2")
	}
	settings := withSetting("processes", map[string]any{"containment": client.ContainmentCgroup})
	t.Run("graceful", func(t *testing.T) {
		config := inConfigDir(t.TempDir())
		a := startAgent(t, config, settings)
		requireDelegatedAgent(t, a)
		sibling := startSibling(t, a)
		tree := newCgroupTree(t, a, "graceful")
		p := tree.start(t, a)
		replay := func(a *Agent) {
			requireDelegatedAgent(t, a)
			requireRepeat(t, a, tree.request, p.ID)
			requireRetainedConflict(t, a, tree.request.RequestID)
			requireLocal(t, tree.parent+".runs", "run\n")
			if got := waitRunning(t, a, p.ID); got.State != client.StateRunning || got.PID != p.PID {
				t.Fatalf("original command changed during replay: %+v", got)
			}
			tree.requireLive(t)
			sibling.requireLive(t)
		}
		replay(a)
		a.Stop()
		b := startAgent(t, config, settings)
		replay(b)
		exerciseLifecycle(t, b, tree, p.ID, sibling)
		requireLocal(t, tree.parent+".runs", "run\n")
	})
	a := startAgent(t, settings)
	requireDelegatedAgent(t, a)
	for _, name := range []string{"forced", "zero_grace", "deadline", "exit", "mixed"} {
		t.Run(name, func(t *testing.T) {
			sibling := startSibling(t, a)
			tree := newCgroupTree(t, a, name)
			p := tree.start(t, a)
			exerciseLifecycle(t, a, tree, p.ID, sibling)
		})
	}
}

func exerciseLifecycle(t *testing.T, a *Agent, tree *cgroupTree, id string, sibling *cgroupSibling) {
	name := tree.scenario
	switch name {
	case "exit":
		tree.exit.open()
	case "deadline":
		// Leave the gate closed until the runner's own timeout.
	default:
		stopProcess(t, a, id)
		if name == "mixed" {
			tree.awaitHoldout(t)
		}
	}
	p := waitFinished(t, a, id)
	// A later lookup can hide missing cleanup evidence in the wait response.
	if p.Cleanup != client.CleanupConfirmed && p.Cleanup != client.CleanupUnconfirmed {
		t.Errorf("wait returned unexpected cleanup %q", p.Cleanup)
	}
	switch name {
	case "exit":
		requireExited(t, p, 4)
		if p.Stop != nil || p.LeftoverChildrenStopped != len(tree.children) {
			t.Fatalf("ordinary exit: stop %+v, leftovers stopped %d", p.Stop, p.LeftoverChildrenStopped)
		}
	case "deadline":
		requireStopped(t, p, client.OutcomeTimedOut, client.StopReasonTimeout, true)
	default:
		requireStopped(t, p, client.OutcomeStopped, client.StopReasonClient, name != "graceful")
	}
	if name == "zero_grace" {
		if p.ExitCode != nil {
			t.Errorf("killed command returned %d", *p.ExitCode)
		}
	} else if name != "exit" && (p.ExitCode == nil || *p.ExitCode != exitStopped) {
		t.Errorf("exit code %s, want %d", describeExitCode(p.ExitCode), exitStopped)
	}
	requireSignalMark(t, tree.parent, name != "exit" && name != "zero_grace")
	if running(t, tree.parent) {
		t.Error("finished command still running")
	}
	tree.checkChildren(t, name != "zero_grace", false)
	// Wait reports the outcome before the agent necessarily confirms drain.
	awaitConfirmed(t, a, id)
	requireCleanupReady(t, a, true)
	fresh := startProcess(t, a, client.StartRequest{ExpectedInstanceID: a.InstanceID, Argv: steps("exit:0")})
	requireExited(t, waitFinished(t, a, fresh.ID), 0)
	sibling.finish(t, a)
}

func awaitConfirmed(t *testing.T, a *Agent, id string) {
	w := observe(caseContext(t), time.Now(), *helperLimit, 8*time.Second)
	defer w.cancel()
	for w.next() {
		p, err := a.Client.Process(w.ctx, id, client.ProcessOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if p.Cleanup == client.CleanupConfirmed && !w.expired() {
			return
		}
		if p.Cleanup != client.CleanupUnconfirmed {
			t.Fatalf("finished command has unexpected cleanup %q", p.Cleanup)
		}
	}
	t.Fatalf("cleanup not confirmed for %s (%s)", id, w)
}

type cgroupSibling struct {
	id, address string
	hold        *gate
}

func startSibling(t *testing.T, a *Agent) *cgroupSibling {
	address := filepath.Join(t.TempDir(), "sibling")
	hold := newGate(t)
	p := startProcess(t, a, client.StartRequest{ExpectedInstanceID: a.InstanceID, Argv: steps("listen:"+address, "await:"+hold.path)})
	awaitFile(t, address)
	s := &cgroupSibling{p.ID, address, hold}
	s.requireLive(t)
	return s
}

func (s *cgroupSibling) requireLive(t *testing.T) {
	t.Helper()
	if !running(t, s.address) {
		t.Fatal("healthy sibling did not survive")
	}
}

func (s *cgroupSibling) finish(t *testing.T, a *Agent) {
	s.requireLive(t)
	s.hold.open()
	requireExited(t, waitFinished(t, a, s.id), 0)
}
