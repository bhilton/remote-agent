package acceptance

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/bhilton/remote-agent/client"
)

// Send exactly one HTTP request so a client helper cannot hide extra reads.
func TestStartReturnsOutcomeAndOutputInOneRequest(t *testing.T) {
	covers(t, "PROC-12", "PROC-2", "ADR 0043")
	t.Parallel()
	bothModes(t, startReturnsOutcomeAndOutputInOneRequest)
}

func startReturnsOutcomeAndOutputInOneRequest(t *testing.T, mode agentMode) {
	agent := mode.start(t)
	req := client.StartRequest{ExpectedInstanceID: agent.InstanceID, RequestID: "short", Argv: steps("out:answer", "err:diagnostic", "exit:7")}
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	response, err := agent.HTTP.Post(agent.BaseURL+"/v1/processes?wait=finished&include_output=true", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("start returned %s: %s", response.Status, data)
	}
	var p client.Process
	if err := json.Unmarshal(data, &p); err != nil {
		t.Fatal(err)
	}
	requireExited(t, &p, 7)
	if p.Stdout == nil || string(p.Stdout.Data) != "answer" || p.Stdout.More || p.Stderr == nil || string(p.Stderr.Data) != "diagnostic" || p.Stderr.More {
		t.Fatalf("unexpected output: %s", data)
	}
	requireRepeat(t, agent, req, p.ID)
}
