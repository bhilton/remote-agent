package acceptance

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/bhilton/remote-agent/client"
)

// A tracked process does not depend on the agent that started it. When the
// agent is killed, the process keeps running and its output keeps being
// captured. An agent that is started afterwards reports the process, its
// exit code and its output, because all of that is read from disk.
//
// A response that was following the output breaks off abnormally when the
// agent dies, so the client can tell that from the normal end.
func TestProcessOutlivesTheAgent(t *testing.T) {
	covers(t, "REL-4", "PROC-2", "LOG-3", "ADR 0003", "ADR 0009", "ADR 0025")
	t.Parallel()
	configDir := t.TempDir()
	agent := startAgent(t, inConfigDir(configDir))
	hold := newGate(t)
	started := startProcess(t, agent, client.StartRequest{
		Argv: steps("line:before", "await:"+hold.path, "line:after", "exit:6"),
	})
	reader, err := agent.Client.ProcessOutput(context.Background(), started.ID, client.Stdout, client.OutputOptions{Follow: true})
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	requireNext(t, reader, "before\n")

	agent.Kill()
	if rest, err := io.ReadAll(reader); err == nil || errors.Is(err, io.EOF) {
		t.Errorf("the followed output ended normally (%q) although the agent was killed", rest)
	}
	// The process goes on and finishes while no agent runs.
	hold.open()

	restarted := startAgent(t, inConfigDir(configDir))
	finished := waitFinished(t, restarted, started.ID)
	requireExited(t, finished, 6)
	if finished.ID != started.ID || finished.PID == 0 {
		t.Errorf("the new agent reports %+v, want the process that the first agent started", finished)
	}
	got := readOutput(t, restarted, started.ID, client.Stdout, client.OutputOptions{Offset: int64(len("before\n")), Follow: true})
	if got != "after\n" {
		t.Errorf("the output after the agent was killed is %q, want %q", got, "after\n")
	}
}
