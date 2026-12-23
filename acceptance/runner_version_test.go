//go:build !acceptance_bundle

package acceptance

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/bhilton/remote-agent/client"
)

func buildVersion(t *testing.T, release string) string {
	t.Helper()
	other := filepath.Join(t.TempDir(), filepath.Base(agentBinary))
	if err := build(other, agentPackage, "-ldflags=-X "+modulePath+"/internal/buildinfo.Version="+release); err != nil {
		t.Fatal(err)
	}
	return other
}

// Two builds of the same sources isolate release attribution from format
// compatibility. Directly restarting a different build exercises recovery
// defensively. The M8 update flow requires idle before switching (ADR 0013).
func TestRunnerVersionAcrossRestarts(t *testing.T) {
	covers(t, "PROC-2", "REL-4", "OPS-2", "ADR 0009", "ADR 0013")
	t.Parallel()
	const release = "1.7.0"
	other := buildVersion(t, release)
	config := inConfigDir(t.TempDir())
	a := startAgent(t, config)
	info, err := a.Client.Agent(t.Context())
	if err != nil || info.Version == "" || info.Version == release {
		t.Fatalf("first build: %+v (%v)", info, err)
	}
	first, second := newGate(t), newGate(t)
	scratch := t.TempDir()
	request := func(a *Agent, id string, g *gate) client.StartRequest {
		return client.StartRequest{ExpectedInstanceID: a.InstanceID, RequestID: id, Argv: steps("mark:"+filepath.Join(scratch, id), "await:"+g.path, "exit:4")}
	}
	one := request(a, "one", first)
	p := startProcess(t, a, one)
	awaitFile(t, filepath.Join(scratch, "one"))
	a.Stop()

	b := startBinary(t, other, nil, nil, config)
	requireRepeat(t, b, one, p.ID)
	requireRunnerVersion(t, b, p.ID, info.Version)
	first.open()
	requireExited(t, waitFinished(t, b, p.ID), 4)
	two := request(b, "two", second)
	q := startProcess(t, b, two)
	awaitFile(t, filepath.Join(scratch, "two"))
	b.Stop()

	back := startAgent(t, config)
	requireRepeat(t, back, two, q.ID)
	requireRunnerVersion(t, back, q.ID, release)
	second.open()
	requireExited(t, waitFinished(t, back, q.ID), 4)
	requireRepeat(t, back, one, p.ID)
	requireLocal(t, filepath.Join(scratch, "one"), "run\n")
	requireLocal(t, filepath.Join(scratch, "two"), "run\n")
	// Wait for the second runner to release its executable on Windows.
	if err := back.Client.DeleteProcess(t.Context(), q.ID); err != nil {
		t.Fatal(err)
	}
}

func requireRunnerVersion(t *testing.T, a *Agent, id, want string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(a.StateDir, "processes", id, "request.json"))
	if err != nil {
		t.Fatal(err)
	}
	var record struct {
		Version string `json:"runner_version"`
	}
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatal(err)
	}
	if record.Version != want {
		t.Errorf("process %s runner_version %q, want %q", id, record.Version, want)
	}
}
