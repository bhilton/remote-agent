package acceptance

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bhilton/remote-agent/client"
	"golang.org/x/sys/unix"
)

// TestStandaloneContainment runs the agent directly in a harness whose
// ordinary account cannot create cgroups (ADR 0051).
func TestStandaloneContainment(t *testing.T) {
	covers(t, "OPS-1", "OPS-7", "OPS-8", "PRIV-1", "PROC-2", "PROC-3", "PROC-5", "REL-4", "FILE-1", "ADR 0051", "ADR 0053")
	if os.Getenv("REMOTE_AGENT_NO_DELEGATION") != "1" {
		t.Skip("requires an ordinary account without cgroup delegation")
	}
	requireDeniedCgroupCreation(t)
	t.Run("lifecycle", standaloneLifecycle)
	cgroup := withSetting("processes", map[string]any{"containment": client.ContainmentCgroup})
	t.Run("normal_cgroup", func(t *testing.T) {
		s := provision(t)
		a := startWithCredentials(t, s.config(t), append(s.settings(), cgroup)...)
		requireStandaloneRefusal(t, a)
	})
	t.Run("dev_default", func(t *testing.T) {
		a := startAgent(t)
		requireGroupWarning(t, a)
		p := startProcess(t, a, client.StartRequest{ExpectedInstanceID: a.InstanceID, Argv: steps("exit:0")})
		requireExited(t, waitFinished(t, a, p.ID), 0)
	})
	t.Run("dev_cgroup", func(t *testing.T) {
		requireStandaloneRefusal(t, startAgent(t, cgroup))
	})
}

func requireDeniedCgroupCreation(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Fatal("standalone test requires an ordinary account")
	}
	data, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		t.Fatal(err)
	}
	path, ok := strings.CutPrefix(strings.TrimSuffix(string(data), "\n"), "0::/")
	if !ok || strings.Contains(path, "\n") || !filepath.IsLocal("./"+path) {
		t.Fatalf("expected unified cgroup v2 membership, got %q", data)
	}
	group := filepath.Join("/sys/fs/cgroup", path)
	if _, err := os.Stat(filepath.Join(group, "cgroup.controllers")); err != nil {
		t.Fatal(err)
	}
	// Delegate=no alone does not establish the account's actual permissions.
	dir, err := os.MkdirTemp(group, "standalone-")
	if err == nil {
		if err := os.Remove(dir); err != nil {
			t.Fatal(err)
		}
		t.Fatalf("unexpectedly created %s", dir)
	}
	if !errors.Is(err, unix.EACCES) {
		t.Fatalf("creating a child in %s: want EACCES, got %v", group, err)
	}
}

func standaloneLifecycle(t *testing.T) {
	s := provision(t)
	cfg := s.config(t)
	startGroups := func() *Agent {
		groups := withSetting("processes", map[string]any{"containment": client.ContainmentProcessGroup})
		a := startWithCredentials(t, cfg, append(s.settings(), groups)...)
		info := requireGroupWarning(t, a)
		if !readyForWork(info, client.ContainmentProcessGroup) {
			t.Fatalf("expected ready process groups: %+v", info)
		}
		return a
	}
	first := startGroups()
	dir := t.TempDir()
	parent, child := filepath.Join(dir, "parent"), filepath.Join(dir, "child")
	hold := newGate(t)
	req := client.StartRequest{ExpectedInstanceID: first.InstanceID, RequestID: "survivor", Argv: steps(
		"out:before", "handle:"+parent+".asked", "listen:"+parent,
		"spawn:handle:"+child+".asked|listen:"+child+"|await:"+hold.path,
		"await:"+hold.path,
	)}
	p := startProcess(t, first, req)
	for _, path := range []string{parent, child} {
		awaitFile(t, path)
		if !running(t, path) {
			t.Fatalf("%s not running before restart", path)
		}
	}
	// The helpers can open both listeners before the runner journals the
	// start. Require that record before expecting it on the first lookup.
	p = waitRunning(t, first, p.ID)
	if p.State != client.StateRunning || p.PID == 0 {
		t.Fatalf("expected a running command before restart, got %+v", p)
	}
	first.Kill()

	// Use the actual normal-mode default, without the portable TLS override.
	next := startWithCredentials(t, cfg, s.settings()...)
	requireStandaloneRefusal(t, next)
	requireDenialLog(t, next)
	live, err := next.Client.Process(t.Context(), p.ID, client.ProcessOptions{})
	if err != nil || live.State != client.StateRunning || live.PID != p.PID || !running(t, parent) || !running(t, child) {
		t.Fatalf("expected live tree after restart, got %+v (%v)", live, err)
	}
	requireRepeat(t, next, req, p.ID)
	requireRetainedConflict(t, next, req.RequestID)
	if got := readOutput(t, next, p.ID, client.Stdout, client.OutputOptions{}); got != "before" {
		t.Fatalf("surviving process stdout = %q", got)
	}
	path := filepath.Join(dir, "diagnostic")
	upload(t, next, path, "diagnostic", client.WriteFileOptions{})
	if got := download(t, next, path, 0); got != "diagnostic" {
		t.Fatalf("downloaded %q, want diagnostic", got)
	}

	mark, anonymous := filepath.Join(dir, "retry"), filepath.Join(dir, "anonymous")
	stale := client.StartRequest{ExpectedInstanceID: first.InstanceID, Argv: steps("mark:" + anonymous)}
	_, _, err = next.Client.StartProcess(t.Context(), stale, client.ProcessOptions{})
	requireErrorCode(t, err, http.StatusConflict, "agent_instance_changed")
	retry := client.StartRequest{ExpectedInstanceID: next.InstanceID, RequestID: "retry", Argv: steps("mark:" + mark)}
	requireDeniedStart(t, next, retry)
	requireDeniedStart(t, next, client.StartRequest{ExpectedInstanceID: next.InstanceID, Argv: steps("mark:" + anonymous)})
	requireOnlyOriginal(t, next, p.ID, mark, anonymous)
	stopProcess(t, next, p.ID)
	requireStopped(t, waitFinished(t, next, p.ID), client.OutcomeStopped, client.StopReasonClient, false)
	for _, path := range []string{parent, child} {
		requireSignalMark(t, path, true)
		if running(t, path) {
			t.Fatalf("%s still running after stop", path)
		}
	}
	requireStandaloneRefusal(t, next)
	requireOnlyOriginal(t, next, p.ID, mark, anonymous)
	next.Stop()

	repaired := startGroups()
	retry.ExpectedInstanceID = repaired.InstanceID
	fresh := startProcess(t, repaired, retry)
	requireExited(t, waitFinished(t, repaired, fresh.ID), 0)
	requireRepeat(t, repaired, retry, fresh.ID)
	requireLocal(t, mark, "run\n")
	if _, err := os.Stat(anonymous); !os.IsNotExist(err) {
		t.Fatalf("anonymous marker after restart: %v", err)
	}
	requireStopped(t, waitFinished(t, repaired, p.ID), client.OutcomeStopped, client.StopReasonClient, false)
}

func requireStandaloneRefusal(t *testing.T, a *Agent) {
	t.Helper()
	info, err := a.Client.Agent(t.Context())
	if err != nil || info.ProcessContainment != client.ContainmentCgroup || info.ProcessContainmentAvailable ||
		!info.ProcessCleanupReady || !info.RequestIndexComplete || info.Elevated == nil || *info.Elevated {
		t.Fatalf("expected unavailable cgroups on an otherwise ready ordinary account: %+v (%v)", info, err)
	}
	requireDeniedStart(t, a, client.StartRequest{ExpectedInstanceID: a.InstanceID, Argv: steps("exit:0")})
}

func requireDeniedStart(t *testing.T, a *Agent, req client.StartRequest) {
	t.Helper()
	_, _, err := a.Client.StartProcess(t.Context(), req, client.ProcessOptions{})
	requireErrorCode(t, err, http.StatusServiceUnavailable, "containment_unavailable")
}

func requireOnlyOriginal(t *testing.T, a *Agent, id string, markers ...string) {
	t.Helper()
	if names := namesIn(t, filepath.Join(a.StateDir, "processes")); len(names) != 1 || names[0] != id {
		t.Fatalf("expected only process %s, got %v", id, names)
	}
	for _, path := range markers {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("expected no marker at %s, got %v", path, err)
		}
	}
}

func requireDenialLog(t *testing.T, a *Agent) {
	t.Helper()
	for _, line := range startupLogLines(t, a) {
		cause, _ := line["error"].(string)
		if line["level"] == "ERROR" && line["process_containment"] == client.ContainmentCgroup && strings.Contains(cause, "permission denied") {
			return
		}
	}
	t.Fatal("missing cgroup permission denial in startup log")
}
