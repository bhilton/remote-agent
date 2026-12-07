package tracker

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/internal/process"
)

// promptness is the promise of PROC-9: a waiting client learns of the end
// within one second of it.
const promptness = time.Second

// requirePrompt fails the test when the wait was answered later than
// promised after the time the records give for the end.
func requirePrompt(t *testing.T, p *process.Process, answered time.Time) {
	t.Helper()
	if !p.Finished() {
		t.Fatalf("the wait was answered with a process that is %s", p.State)
	}
	if late := answered.Sub(p.FinishedAt); late > promptness {
		t.Errorf("the wait was answered %s after the process finished, want within %s", late, promptness)
	}
}

// A wait that is already open when the process ends is answered by the end
// itself. The timeout is far away, so only that can answer it.
func TestWaitIsAnsweredWhenTheProcessEnds(t *testing.T) {
	f := newFixture(t)
	gate := f.gate()
	p := f.start(standIn(gate.await() + ";exit:5"))
	f.waitRunning(p.ID)

	time.AfterFunc(50*time.Millisecond, gate.open)
	finished, err := f.Wait(context.Background(), p.ID, 10*time.Minute)
	answered := time.Now()
	if err != nil {
		t.Fatal(err)
	}
	requirePrompt(t, finished, answered)
	requireExited(t, finished, 5)
}

// After an agent restart the runner is not this agent's child, so nothing
// announces its end. The wait must still be answered within the promise.
func TestWaitIsAnsweredForAProcessOfAnEarlierAgent(t *testing.T) {
	earlier := newFixture(t)
	gate := earlier.gate()
	p := earlier.start(standIn(gate.await() + ";exit:6"))
	earlier.waitRunning(p.ID)

	restarted := fixtureAt(t, earlier.root, "")
	time.AfterFunc(50*time.Millisecond, gate.open)
	finished, err := restarted.Wait(context.Background(), p.ID, 10*time.Minute)
	answered := time.Now()
	if err != nil {
		t.Fatal(err)
	}
	requirePrompt(t, finished, answered)
	requireExited(t, finished, 6)
}

func TestWaitForAFinishedProcessAnswersAtOnce(t *testing.T) {
	f := newFixture(t)
	p := f.start(standIn("exit:0"))
	f.waitFinished(p.ID)

	began := time.Now()
	finished, err := f.Wait(context.Background(), p.ID, 10*time.Minute)
	if err != nil || !finished.Finished() {
		t.Fatalf("Wait = %+v, %v", finished, err)
	}
	if took := time.Since(began); took > promptness {
		t.Errorf("the wait for a finished process took %s", took)
	}
}

// At its timeout a wait answers with the process as it is. The client then
// knows the agent is alive and asks again (ADR 0016).
func TestWaitAnswersAtItsTimeout(t *testing.T) {
	f := newFixture(t)
	gate := f.gate()
	p := f.start(standIn(gate.await()))

	const timeout = 300 * time.Millisecond
	began := time.Now()
	current, err := f.Wait(context.Background(), p.ID, timeout)
	took := time.Since(began)
	if err != nil {
		t.Fatal(err)
	}
	if current.Finished() {
		t.Errorf("the process is reported as finished while it waits at the gate")
	}
	if took < timeout || took > timeout+5*time.Second {
		t.Errorf("the wait took %s, want about %s", took, timeout)
	}
}

// A wait ends when its request does, for example because the client went
// away or the agent stops. It must not hold the agent's shutdown.
func TestWaitEndsWithItsContext(t *testing.T) {
	f := newFixture(t)
	gate := f.gate()
	p := f.start(standIn(gate.await()))

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	began := time.Now()
	current, err := f.Wait(ctx, p.ID, 10*time.Minute)
	if err != nil || current == nil || current.Finished() {
		t.Fatalf("Wait = %+v, %v; want the unfinished process", current, err)
	}
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("the wait went on for %s after its context was done", took)
	}
}

func TestWaitForAnUnknownProcess(t *testing.T) {
	f := newFixture(t)
	for _, id := range []string{"01ARYZ6S410000000000000000", "nonsense"} {
		if _, err := f.Wait(context.Background(), id, time.Minute); !errors.Is(err, process.ErrNotFound) {
			t.Errorf("Wait(%q) error = %v, want process.ErrNotFound", id, err)
		}
	}
}
