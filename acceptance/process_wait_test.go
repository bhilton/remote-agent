package acceptance

import (
	"context"
	"flag"
	"net/http/httptrace"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

var qualifyProc9 = flag.Bool("qualify-proc9", false, "measure completion latency on an idle target")

// TestWaitForCompletion checks that one pending request returns the outcome.
func TestWaitForCompletion(t *testing.T) {
	covers(t, "PROC-9", "ADR 0016")
	t.Parallel()
	bothModes(t, func(t *testing.T, mode agentMode) {
		waitForCompletion(t, mode.start(t), nil)
	})
}

// TestProcessCompletionLatency runs separately because concurrent storage
// activity can stall the synchronous journal flush (ADR 0016).
func TestProcessCompletionLatency(t *testing.T) {
	covers(t, "PROC-9", "ADR 0016")
	if !*qualifyProc9 {
		t.Skip("run alone with -qualify-proc9 on an idle target")
	}
	bothModes(t, func(t *testing.T, mode agentMode) {
		if delay := waitForCompletion(t, mode.start(t), nil); delay < 0 || delay > time.Second {
			t.Errorf("completion latency %s outside [0, 1s]", delay)
		}
	})
}

func waitForCompletion(t *testing.T, agent *Agent, load func(context.Context) error) time.Duration {
	hold := newGate(t)
	started := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: steps("await:"+hold.path, "exit:5")})
	waitRunning(t, agent, started.ID)

	var operations atomic.Uint64
	if load != nil {
		finish := startCompletionLoad(t, load, &operations)
		defer finish()
	}

	type answer struct {
		process *client.Process
		err     error
		at      time.Time
	}
	answered := make(chan answer, 1)
	// A write establishes that the client sent the request. Only the tracker
	// tests can observe the subscription itself.
	sent := make(chan error, 1)
	var writes atomic.Int32
	trace := &httptrace.ClientTrace{WroteRequest: func(info httptrace.WroteRequestInfo) {
		if writes.Add(1) == 1 {
			sent <- info.Err
		}
	}}
	// Stop well before the server timeout, which could return the final
	// record even if the notification were lost.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	go func() {
		p, err := agent.Client.Process(httptrace.WithClientTrace(ctx, trace), started.ID, client.ProcessOptions{Wait: true, WaitTimeout: 30 * time.Second})
		answered <- answer{p, err, time.Now()}
	}()
	select {
	case err := <-sent:
		if err != nil {
			t.Fatalf("sending wait: %v", err)
		}
	case early := <-answered:
		t.Fatalf("wait returned before the gate opened: %+v, %v", early.process, early.err)
	case <-ctx.Done():
		t.Fatalf("sending wait: %v", ctx.Err())
	}
	before := operations.Load()
	select {
	case early := <-answered:
		t.Fatalf("wait returned before the gate opened: %+v, %v", early.process, early.err)
	case <-time.After(500 * time.Millisecond):
	case <-ctx.Done():
		t.Fatalf("holding wait: %v", ctx.Err())
	}
	during := operations.Load() - before
	opened := time.Now()
	hold.open()

	var got answer
	select {
	case got = <-answered:
	case <-ctx.Done():
		t.Fatalf("waiting for completion: %v", ctx.Err())
	}
	if got.err != nil {
		t.Fatal(got.err)
	}
	if err := ctx.Err(); err != nil {
		t.Fatalf("waiting for completion: %v", err)
	}
	if n := writes.Load(); n != 1 {
		t.Fatalf("sent %d wait requests, want one", n)
	}
	if got.at.Before(opened) {
		t.Fatal("wait returned before the gate opened")
	}
	requireExited(t, got.process, 5)
	if got.process.FinishedAt == nil {
		t.Fatal("finished process has no finished_at")
	}
	delay := got.at.Sub(*got.process.FinishedAt)
	t.Logf("finished_at=%s returned=%s latency=%s", got.process.FinishedAt.Format(time.RFC3339Nano), got.at.UTC().Format(time.RFC3339Nano), delay)
	if load != nil {
		t.Logf("operations_during_hold=%d gate_to_return=%s", during, got.at.Sub(opened))
		if delay < 0 {
			t.Errorf("negative completion latency %s", delay)
		}
		if during == 0 {
			t.Error("no load operation completed while the wait was held")
		}
	}
	return delay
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
