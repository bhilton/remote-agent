package tracker

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bhilton/remote-agent/internal/process"
)

// Wait can return a record without an error on either timeout or
// cancellation. Neither is evidence that completion woke the waiter.
func requireWaitExit(t *testing.T, f *fixture, id string, code int64) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	finished, err := f.Wait(ctx, id, 30*time.Second)
	if err != nil || ctx.Err() != nil || !finished.Finished() {
		t.Fatalf("Wait = %+v, %v, watchdog: %v", finished, err, ctx.Err())
	}
	requireExited(t, finished, code)
}

// A wait that is already open when the process ends is answered by the end
// itself. The timeout is far away, so only that can answer it.
func TestWaitIsAnsweredWhenTheProcessEnds(t *testing.T) {
	f := newFixture(t)
	gate := f.gate()
	p := f.start(standIn(gate.await() + ";exit:5"))
	f.waitRunning(p.ID)

	time.AfterFunc(50*time.Millisecond, gate.open)
	requireWaitExit(t, f, p.ID, 5)
}

// After an agent restart the runner is not this agent's child, so nothing
// announces its end. The new tracker must discover the outcome by polling.
func TestWaitIsAnsweredForAProcessOfAnEarlierAgent(t *testing.T) {
	earlier := newFixture(t)
	gate := earlier.gate()
	p := earlier.start(standIn(gate.await() + ";exit:6"))
	earlier.waitRunning(p.ID)

	restarted := fixtureAt(t, earlier.root, "")
	time.AfterFunc(50*time.Millisecond, gate.open)
	requireWaitExit(t, restarted, p.ID, 6)
}

func TestWaitForAFinishedProcessAnswersAtOnce(t *testing.T) {
	f := newFixture(t)
	p := f.start(standIn("exit:0"))
	f.waitFinished(p.ID)

	requireWaitExit(t, f, p.ID, 0)
}

// A runner can finish after subscription but before Wait selects on
// the channel. The signal must still be observable at that point.
func TestCompletionBeforeSelect(t *testing.T) {
	c := newChanges()
	c.own(leftID)
	changed, owned := c.next(leftID)
	if !owned {
		t.Fatal("subscription missed runner ownership")
	}
	c.disown(leftID)
	select {
	case <-changed:
	default:
		t.Fatal("subscription missed the runner's exit")
	}
}

func TestWaitForRunnerNotification(t *testing.T) {
	t.Run("owned", func(t *testing.T) { testRunnerNotification(t, true) })
	t.Run("adopted", func(t *testing.T) { testRunnerNotification(t, false) })
}

func testRunnerNotification(t *testing.T, owned bool) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		dir := left(t, f.root, "", true)
		unlock, err := dir.LockRunner()
		if err != nil {
			t.Fatal(err)
		}
		defer unlock()
		if owned {
			f.changes.own(leftID)
		}

		var result *process.Process
		var waitErr error
		go func() {
			result, waitErr = f.Wait(t.Context(), leftID, 30*time.Second)
		}()
		synctest.Wait()
		if result != nil || waitErr != nil {
			t.Fatalf("wait returned before completion: %+v, %v", result, waitErr)
		}
		journal, err := process.OpenJournal(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer journal.Close()
		if err := journal.Append(process.Exited(time.Now().UTC(), 5)); err != nil {
			t.Fatal(err)
		}

		if owned {
			// Publication alone must not wake a wait for our own runner.
			time.Sleep(time.Second)
			synctest.Wait()
			if result != nil || waitErr != nil {
				t.Fatalf("owned wait returned before notification: %+v, %v", result, waitErr)
			}
			f.changes.disown(leftID)
		} else {
			// A slower poll must not silently extend the PROC-9 budget.
			time.Sleep(min(adoptedPollInterval, time.Second))
		}
		synctest.Wait()
		if waitErr != nil || result == nil || !result.Finished() {
			t.Fatalf("wait after notification or first adopted poll: %+v, %v", result, waitErr)
		}
		requireExited(t, result, 5)
	})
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
