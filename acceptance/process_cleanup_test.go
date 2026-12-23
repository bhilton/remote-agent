package acceptance

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

// requireUnknown fails the case unless the agent has no process with the
// ID.
func requireUnknown(t *testing.T, agent *Agent, id string) {
	t.Helper()
	_, err := agent.Client.Process(context.Background(), id, client.ProcessOptions{})
	requireErrorCode(t, err, http.StatusNotFound, "process_not_found")
}

// A client removes a finished process when it has what it needs. The
// records and the captured output are then gone from the disk, the process
// is unknown, and its request_id is free for a new process.
func TestDeleteRemovesAFinishedProcess(t *testing.T) {
	covers(t, "OPS-6", "ADR 0030")
	t.Parallel()
	agent := startAgent(t)
	ctx := context.Background()
	request := client.StartRequest{ExpectedInstanceID: agent.InstanceID, RequestID: "run-1", Argv: steps("line:kept until removed", "exit:0")}
	started := startProcess(t, agent, request)
	requireExited(t, waitFinished(t, agent, started.ID), 0)
	other := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: steps("exit:0")})
	waitFinished(t, agent, other.ID)
	directory := filepath.Join(agent.StateDir, "processes", started.ID)
	if !exists(directory) {
		t.Fatalf("the process has no directory %s before it is removed", directory)
	}

	if err := agent.Client.DeleteProcess(ctx, started.ID); err != nil {
		t.Fatalf("removing the process: %v", err)
	}
	requireUnknown(t, agent, started.ID)
	if exists(directory) {
		t.Errorf("%s is still there after the process was removed", directory)
	}
	_, err := agent.Client.ProcessOutput(ctx, started.ID, client.Stdout, client.OutputOptions{})
	requireErrorCode(t, err, http.StatusNotFound, "process_not_found")
	// Only the named process is removed.
	if all, err := agent.Client.Processes(ctx, client.ProcessFilter{}); err != nil || len(all) != 1 || all[0].ID != other.ID {
		t.Errorf("after the removal the agent lists %+v, %v; want the other process alone", all, err)
	}
	// A second removal finds nothing.
	requireErrorCode(t, agent.Client.DeleteProcess(ctx, started.ID), http.StatusNotFound, "process_not_found")

	// The request_id starts a new process, also with other content.
	request.Argv = steps("exit:7")
	again := startProcess(t, agent, request)
	if again.ID == started.ID {
		t.Errorf("the new process has the ID of the removed one, %s", again.ID)
	}
	requireExited(t, waitFinished(t, agent, again.ID), 7)
}

// A process that has not finished is not removed. The client stops it and
// waits for it first.
func TestDeleteRefusesAProcessThatHasNotFinished(t *testing.T) {
	covers(t, "OPS-6", "ADR 0030")
	t.Parallel()
	agent := startAgent(t)
	ctx := context.Background()
	hold := newGate(t)
	started := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: steps("await:"+hold.path, "exit:3")})
	// Both before and after the command is started.
	requireErrorCode(t, agent.Client.DeleteProcess(ctx, started.ID), http.StatusConflict, "process_not_finished")
	waitRunning(t, agent, started.ID)
	requireErrorCode(t, agent.Client.DeleteProcess(ctx, started.ID), http.StatusConflict, "process_not_finished")
	if status, code := sendRaw(t, agent, http.MethodDelete, "/v1/processes/"+started.ID+"?force=true", ""); status != http.StatusBadRequest || code != "invalid_request" {
		t.Errorf("a removal with a query parameter got status %d with code %q, want 400 with invalid_request", status, code)
	}

	hold.open()
	requireExited(t, waitFinished(t, agent, started.ID), 3)
	if err := agent.Client.DeleteProcess(ctx, started.ID); err != nil {
		t.Errorf("removing the process after it finished: %v", err)
	}
	requireUnknown(t, agent, started.ID)
}

// ageLimit sets the age past which the agent removes finished processes by
// itself.
func ageLimit(seconds int) setupOption {
	return withSetting("processes", map[string]any{"max_age_seconds": seconds})
}

// The age limit is the backstop for a client that never removes anything:
// a process that finished longer ago is removed by the agent. A process
// that has not finished has no age.
func TestFinishedProcessesPastTheAgeLimitAreRemoved(t *testing.T) {
	covers(t, "OPS-6", "ADR 0030")
	t.Parallel()
	agent := startAgent(t, ageLimit(1))
	ctx := context.Background()
	hold := newGate(t)
	running := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: steps("await:"+hold.path, "exit:3")})
	started := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: steps("exit:0")})
	finished := waitFinished(t, agent, started.ID)

	w := observe(caseContext(t), time.Now(), *processLimit, processTimeout)
	defer w.cancel()
	var err error
	for w.next() {
		_, err = agent.Client.Process(w.ctx, started.ID, client.ProcessOptions{})
		if err != nil {
			break
		}
	}
	if err == nil || w.expired() || interrupted(err) {
		t.Fatalf("waiting for removal of %s (%s), age %s, error %v", started.ID, w, time.Since(*finished.FinishedAt), err)
	}
	requireErrorCode(t, err, http.StatusNotFound, "process_not_found")
	if age := time.Since(*finished.FinishedAt); age < time.Second {
		t.Errorf("the process was removed %s after it finished, before the age limit of one second", age)
	}
	if exists(filepath.Join(agent.StateDir, "processes", started.ID)) {
		t.Error("the directory of the removed process is still there")
	}
	// Older than the limit, but not finished.
	if p, err := agent.Client.Process(ctx, running.ID, client.ProcessOptions{}); err != nil || p.State != client.StateRunning {
		t.Errorf("the process that has not finished: %+v, %v; want it running", p, err)
	}
	hold.open()
	requireExited(t, waitFinished(t, agent, running.ID), 3)
}

// The age limit is applied when the agent starts, before it serves, so a
// process that passed the limit while no agent ran is not reported again.
// Without a limit nothing is removed.
func TestAgeLimitIsAppliedWhenTheAgentStarts(t *testing.T) {
	covers(t, "OPS-6", "ADR 0030")
	t.Parallel()
	configDir := t.TempDir()
	agent := startAgent(t, inConfigDir(configDir), ageLimit(0))
	started := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: steps("exit:0")})
	waitFinished(t, agent, started.ID)
	select {
	case <-time.After(1500 * time.Millisecond):
	case <-caseContext(t).Done():
		t.Fatal("case expired during age observation")
	}
	if _, err := agent.Client.Process(context.Background(), started.ID, client.ProcessOptions{}); err != nil {
		t.Fatalf("with no age limit, the process is gone after 1.5 seconds: %v", err)
	}
	agent.Stop()

	restarted := startAgent(t, inConfigDir(configDir), ageLimit(1))
	requireUnknown(t, restarted, started.ID)
}
