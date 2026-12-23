package acceptance

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/bhilton/remote-agent/client"
)

// A missing request in a published directory can hide a command that ran.
// Restoring the bytes alone cannot restore the running agent's index.
func TestIncompleteRequestRecovery(t *testing.T) {
	covers(t, "PROC-2", "REL-2", "REL-4", "ADR 0027", "ADR 0053")
	t.Parallel()
	bothModes(t, incompleteRequestRecovery)
}

func incompleteRequestRecovery(t *testing.T, mode agentMode) {
	config := inConfigDir(t.TempDir())
	agent := mode.start(t, config)
	marks := filepath.Join(t.TempDir(), "marks")
	req := client.StartRequest{ExpectedInstanceID: agent.InstanceID, RequestID: "lost", Argv: steps("mark:"+marks, "exit:4")}
	first := startProcess(t, agent, req)
	requireExited(t, waitFinished(t, agent, first.ID), 4)
	ready := filepath.Join(t.TempDir(), "ready")
	hold := newGate(t)
	live := client.StartRequest{ExpectedInstanceID: agent.InstanceID, RequestID: "live", Argv: steps("handle:"+filepath.Join(t.TempDir(), "asked"), "mark:"+ready, "await:"+hold.path)}
	running := startProcess(t, agent, live)
	awaitFile(t, ready)
	root := filepath.Join(agent.StateDir, "processes")
	path := filepath.Join(root, first.ID, "request.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Before restart the original index still reserves this ID.
	writeLocal(t, path, "{")
	_, _, err = agent.Client.StartProcess(t.Context(), req, client.ProcessOptions{Wait: true})
	requireErrorCode(t, err, http.StatusInternalServerError, "internal")
	agent.Stop()

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	degraded := mode.start(t, config)
	refuse := func(request client.StartRequest) {
		t.Helper()
		_, _, err := degraded.Client.StartProcess(t.Context(), request, client.ProcessOptions{Wait: true})
		requireErrorCode(t, err, http.StatusServiceUnavailable, "request_index_incomplete")
	}
	refuse(req)
	// A missing record can hide a historical request without an instance.
	status, code := sendRaw(t, degraded, http.MethodPost, "/v1/processes", `{"request_id":"lost","argv":["unused"]}`)
	if status != http.StatusServiceUnavailable || code != "request_index_incomplete" {
		t.Fatalf("historical replay returned %d %s", status, code)
	}
	requireRecoveryStatus(t, degraded, false)
	requireErrorCode(t, degraded.Client.DeleteProcess(t.Context(), first.ID), http.StatusConflict, "process_record_unresolved")
	requireRepeat(t, degraded, live, running.ID)
	stopProcess(t, degraded, running.ID)
	requireStopped(t, waitFinished(t, degraded, running.ID), client.OutcomeStopped, client.StopReasonClient, false)
	writeLocal(t, path, string(data))
	requireErrorCode(t, degraded.Client.DeleteProcess(t.Context(), first.ID), http.StatusConflict, "process_record_unresolved")
	_, _, err = degraded.Client.StartProcess(t.Context(), client.StartRequest{ExpectedInstanceID: degraded.InstanceID}, client.ProcessOptions{})
	requireErrorCode(t, err, http.StatusBadRequest, "invalid_request")
	refuse(req)
	for _, id := range []string{"fresh", ""} {
		refuse(client.StartRequest{ExpectedInstanceID: degraded.InstanceID, RequestID: id, Argv: req.Argv})
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 2 {
		t.Fatalf("unexpected process directories %v (%v)", entries, err)
	}
	degraded.Stop()
	repaired := mode.start(t, config)
	requireRecoveryStatus(t, repaired, true)
	requireRepeat(t, repaired, req, first.ID)
	requireLocal(t, marks, "run\n")
	next := startProcess(t, repaired, client.StartRequest{ExpectedInstanceID: repaired.InstanceID, Argv: steps("exit:0")})
	requireExited(t, waitFinished(t, repaired, next.ID), 0)
}

func requireRecoveryStatus(t *testing.T, agent *Agent, complete bool) {
	t.Helper()
	info, err := agent.Client.Agent(t.Context())
	if err != nil || info.RequestIndexComplete != complete {
		t.Fatalf("agent info %+v (%v), want request_index_complete=%t", info, err, complete)
	}
}
