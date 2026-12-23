package acceptance

import (
	"context"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

// A client that waits for a process learns that it finished within one
// second of the end, through one request that stays open in the meantime.
func TestWaitingClientLearnsOfTheEndWithinOneSecond(t *testing.T) {
	covers(t, "PROC-9", "ADR 0016")
	t.Parallel()
	bothModes(t, waitingClientLearnsOfTheEndWithinOneSecond)
}

func waitingClientLearnsOfTheEndWithinOneSecond(t *testing.T, mode agentMode) {
	agent := mode.start(t)
	hold := newGate(t)
	started := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: steps("await:"+hold.path, "exit:5")})
	waitRunning(t, agent, started.ID)

	type answer struct {
		process *client.Process
		err     error
		at      time.Time
	}
	answered := make(chan answer, 1)
	asked := time.Now()
	go func() {
		p, err := agent.Client.Process(context.Background(), started.ID, client.ProcessOptions{Wait: true, WaitTimeout: 30 * time.Second})
		answered <- answer{p, err, time.Now()}
	}()
	// The request must be waiting at the agent when the process ends.
	select {
	case early := <-answered:
		t.Fatalf("the wait answered while the process was still running: %+v, %v", early.process, early.err)
	case <-time.After(500 * time.Millisecond):
	}
	hold.open()

	got := <-answered
	if got.err != nil {
		t.Fatal(got.err)
	}
	requireExited(t, got.process, 5)
	delay := got.at.Sub(*got.process.FinishedAt)
	t.Logf("the answer arrived %s after the process finished, %s after the wait began", delay, got.at.Sub(asked))
	if delay > time.Second {
		t.Errorf("the answer arrived %s after the process finished, want within one second", delay)
	}
}

// When the timeout of a wait passes first, the answer is the process as it
// is, still running, and the client asks again. A wait for a process that
// has already finished answers at once.
func TestWaitAnswersAtItsTimeout(t *testing.T) {
	covers(t, "PROC-9", "ADR 0016")
	t.Parallel()
	bothModes(t, waitAnswersAtItsTimeout)
}

func waitAnswersAtItsTimeout(t *testing.T, mode agentMode) {
	agent := mode.start(t)
	hold := newGate(t)
	started := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: steps("await:" + hold.path)})
	waitRunning(t, agent, started.ID)

	asked := time.Now()
	p, err := agent.Client.Process(context.Background(), started.ID, client.ProcessOptions{Wait: true, WaitTimeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(asked); p.State != client.StateRunning || took < 900*time.Millisecond || took > 10*time.Second {
		t.Errorf("the wait answered after %s with state %q, want the running process after one second", took, p.State)
	}

	hold.open()
	requireExited(t, waitFinished(t, agent, started.ID), 0)
	asked = time.Now()
	p, err = agent.Client.Process(context.Background(), started.ID, client.ProcessOptions{Wait: true, WaitTimeout: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(asked); p.State != client.StateFinished || took > 5*time.Second {
		t.Errorf("the wait for a finished process answered after %s with state %q, want an answer at once", took, p.State)
	}
}
