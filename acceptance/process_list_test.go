package acceptance

import (
	"context"
	"net/http"
	"testing"

	"github.com/bhilton/remote-agent/client"
)

// idsOf returns the IDs of the listed processes, in order.
func idsOf(processes []client.Process) []string {
	ids := make([]string, 0, len(processes))
	for _, p := range processes {
		ids = append(ids, p.ID)
	}
	return ids
}

// list returns the IDs of the processes that the filter selects.
func list(t *testing.T, agent *Agent, filter client.ProcessFilter) []string {
	t.Helper()
	processes, err := agent.Client.Processes(context.Background(), filter)
	if err != nil {
		t.Fatalf("listing processes: %v", err)
	}
	return idsOf(processes)
}

func requireIDs(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%s: got %v, want %v", what, got, want)
		return
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%s: got %v, want %v", what, got, want)
			return
		}
	}
}

// Every command is tracked: the agent lists the processes it has records
// of, oldest first, finished ones included, and a list can be narrowed by
// state and by label.
func TestProcessesAreListed(t *testing.T) {
	covers(t, "PROC-2", "CONN-4")
	t.Parallel()
	agent := startAgent(t)
	if ids := list(t, agent, client.ProcessFilter{}); len(ids) != 0 {
		t.Fatalf("a new agent lists %v, want no processes", ids)
	}
	hold := newGate(t)
	first := startProcess(t, agent, client.StartRequest{Argv: steps("exit:0"), Labels: map[string]string{"suite": "a", "part": "1"}})
	second := startProcess(t, agent, client.StartRequest{Argv: steps("await:" + hold.path), Labels: map[string]string{"suite": "a", "part": "2"}})
	third := startProcess(t, agent, client.StartRequest{Argv: steps("exit:1"), Labels: map[string]string{"suite": "b"}})
	waitFinished(t, agent, first.ID)
	waitFinished(t, agent, third.ID)
	waitRunning(t, agent, second.ID)

	requireIDs(t, "all", list(t, agent, client.ProcessFilter{}), first.ID, second.ID, third.ID)
	requireIDs(t, "running", list(t, agent, client.ProcessFilter{State: client.StateRunning}), second.ID)
	requireIDs(t, "finished", list(t, agent, client.ProcessFilter{State: client.StateFinished}), first.ID, third.ID)
	requireIDs(t, "accepted", list(t, agent, client.ProcessFilter{State: client.StateAccepted}))
	requireIDs(t, "suite a", list(t, agent, client.ProcessFilter{Labels: map[string]string{"suite": "a"}}), first.ID, second.ID)
	requireIDs(t, "suite a, part 2", list(t, agent, client.ProcessFilter{Labels: map[string]string{"suite": "a", "part": "2"}}), second.ID)
	requireIDs(t, "suite a, finished", list(t, agent,
		client.ProcessFilter{State: client.StateFinished, Labels: map[string]string{"suite": "a"}}), first.ID)
	requireIDs(t, "no such label", list(t, agent, client.ProcessFilter{Labels: map[string]string{"suite": "c"}}))

	// A second client sees the same processes: there is no ownership.
	other, err := client.New(agent.BaseURL, client.WithHTTPClient(agent.HTTP))
	if err != nil {
		t.Fatal(err)
	}
	seen, err := other.Process(context.Background(), second.ID)
	if err != nil || seen.State != client.StateRunning || seen.Labels["part"] != "2" {
		t.Errorf("another client sees %+v (%v), want the running process", seen, err)
	}

	hold.open()
	requireExited(t, waitFinished(t, agent, second.ID), 0)
}

// A process that the agent has no record of is reported as such, with a
// code of its own, so that a client can tell it from a mistyped path.
func TestUnknownProcess(t *testing.T) {
	covers(t, "PROC-2", "ADR 0012")
	t.Parallel()
	agent := startAgent(t)
	ids := map[string]string{
		"well-formed": "01M98HPQ42SGQHTF9182MKA04J",
		"malformed":   "no-such-process",
		"lower case":  "01m98hpq42sgqhtf9182mka04j",
		"too long":    "01M98HPQ42SGQHTF9182MKA04J0",
	}
	for name, id := range ids {
		t.Run(name, func(t *testing.T) {
			_, err := agent.Client.Process(context.Background(), id)
			requireErrorCode(t, err, http.StatusNotFound, "process_not_found")
			_, err = agent.Client.WaitProcess(context.Background(), id, 0)
			requireErrorCode(t, err, http.StatusNotFound, "process_not_found")
			_, err = agent.Client.ProcessOutput(context.Background(), id, client.Stdout, client.OutputOptions{})
			requireErrorCode(t, err, http.StatusNotFound, "process_not_found")
		})
	}
}
