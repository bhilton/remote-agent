package tracker

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/internal/process"
)

func requireStopped(t *testing.T, p *process.Process) {
	t.Helper()
	if p.Outcome != process.OutcomeStopped || p.Stop == nil || p.Stop.Reason != process.StopClient {
		t.Fatalf("outcome %q with stop %+v (%s), want stopped at a client's request", p.Outcome, p.Stop, p.Detail)
	}
}

// A stop is asked of the runner, which carries it out. The answer shows the
// stop at once, and a second request finds the process finished.
func TestStop(t *testing.T) {
	f := newFixture(t)
	p := f.start(standIn(f.gate().await()))
	f.waitRunning(p.ID)

	stopping, asked, err := f.Stop(p.ID)
	if err != nil || !asked || stopping.Stop == nil || stopping.Stop.Reason != process.StopClient {
		t.Fatalf("Stop = %+v, asked %v, %v; want the stop on record", stopping, asked, err)
	}
	requireStopped(t, f.waitFinished(p.ID))

	after, asked, err := f.Stop(p.ID)
	if err != nil || asked || after.Outcome != process.OutcomeStopped {
		t.Errorf("Stop after the end = outcome %q, asked %v, %v; want the finished process and nothing asked", after.Outcome, asked, err)
	}
	if _, _, err := f.Stop("01ARYZ6S410000000000000000"); !errors.Is(err, process.ErrNotFound) {
		t.Errorf("Stop of an unknown process: %v, want ErrNotFound", err)
	}
}

// Stop requests for one process that arrive at the same moment are all
// answered, and with the same stop: the first request stands, and the
// others find it there.
//
// They used to write the request under one temporary name, and some were
// answered with an error. Had they all been written, the last would have
// replaced the first and its time.
func TestStopFromSeveralRequestsAtOnce(t *testing.T) {
	f := newFixture(t)
	p := f.start(standIn(f.gate().await()))
	f.waitRunning(p.ID)

	const requests = 32
	var group sync.WaitGroup
	times := make(chan time.Time, requests)
	release := make(chan struct{})
	for i := range requests {
		group.Go(func() {
			<-release
			// Spread arrivals across the first publication without delaying the writer.
			time.Sleep(time.Duration(i) * 250 * time.Microsecond)
			stopping, _, err := f.Stop(p.ID)
			switch {
			case err != nil:
				t.Errorf("Stop: %v", err)
			case stopping.Stop == nil:
				t.Errorf("Stop answered without the stop on record: %+v", stopping)
			default:
				times <- stopping.Stop.RequestedAt
			}
		})
	}
	close(release)
	group.Wait()
	close(times)
	var first time.Time
	for at := range times {
		if first.IsZero() {
			first = at
		}
		if !at.Equal(first) {
			t.Errorf("two answers name different stop requests: %s and %s", first, at)
		}
	}
	finished := f.waitFinished(p.ID)
	requireStopped(t, finished)
	if !finished.Stop.RequestedAt.Equal(first) {
		t.Errorf("the finished process names the stop request of %s, the answers that of %s", finished.Stop.RequestedAt, first)
	}
}

// The request reaches a runner that an earlier agent started: it is a file
// in the process directory, not something between two processes.
func TestStopOfAProcessOfAnEarlierAgent(t *testing.T) {
	earlier := newFixture(t)
	p := earlier.start(standIn(earlier.gate().await()))
	earlier.waitRunning(p.ID)

	restarted := fixtureAt(t, earlier.root, "")
	if _, asked, err := restarted.Stop(p.ID); err != nil || !asked {
		t.Fatalf("Stop: asked %v, %v", asked, err)
	}
	requireStopped(t, restarted.waitFinished(p.ID))
}

// Delete removes a finished process and nothing else, and makes its request
// ID free again.
func TestDelete(t *testing.T) {
	f := newFixture(t)
	request := standIn("out:kept;exit:0")
	request.RequestID = "r1"
	p := f.start(request)
	running := f.start(standIn(f.gate().await()))
	f.waitFinished(p.ID)

	if err := f.Delete(running.ID); !errors.Is(err, ErrNotFinished) {
		t.Errorf("Delete of a running process: %v, want ErrNotFinished", err)
	}
	if err := f.Delete(p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Get(p.ID); !errors.Is(err, process.ErrNotFound) {
		t.Errorf("Get after the removal: %v, want ErrNotFound", err)
	}
	if _, err := os.Stat(filepath.Join(f.root, p.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the process directory is still there: %v", err)
	}
	if err := f.Delete(p.ID); !errors.Is(err, process.ErrNotFound) {
		t.Errorf("a second Delete: %v, want ErrNotFound", err)
	}
	if still, err := f.Get(running.ID); err != nil || still.Finished() {
		t.Errorf("the other process: %+v, %v; want it untouched", still, err)
	}

	// The request ID is free: other content under it is a new process and
	// no reuse.
	again := standIn("exit:3")
	again.RequestID = "r1"
	if started := f.start(again); started.ID == p.ID {
		t.Error("the new process has the ID of the removed one")
	}
}

// A process is finished on record before its runner has exited, and the
// agent reads the records once more when it has. A removal in between waits
// for that read. Without the wait the agent met a directory that was gone
// and reported records that it could not read; had it met a directory that
// was half gone, it would have taken the runner for lost and written a
// verdict into what was being removed.
func TestDeleteWhileTheRunnerIsOnItsWayOut(t *testing.T) {
	f := fixtureAt(t, storeRoot(t), faultLinger)
	p := f.start(standIn("exit:0"))
	// Not a wait for the process: that could return only when the runner
	// has exited, which is too late for what this test is about.
	waitFor(t, "the outcome on record", func() bool {
		got, err := f.Get(p.ID)
		return err == nil && got.Finished()
	})

	if err := f.Delete(p.ID); err != nil {
		t.Fatal(err)
	}
	f.awaitRunnerEnd(p.ID)
	log := f.log.String()
	if strings.Contains(log, "cannot be read") || strings.Contains(log, "without recording an outcome") {
		t.Errorf("the agent read the records of the process after they were removed: %s", log)
	}
	if !strings.Contains(log, "process finished") || !strings.Contains(log, "process removed") {
		t.Errorf("the log does not show the process finished and then removed: %s", log)
	}
	if entries, err := os.ReadDir(f.root); err != nil || len(entries) != 0 {
		t.Errorf("the store holds %d entries after the removal (%v), want none", len(entries), err)
	}
}

// The request ID of a removed process is also free for an agent that starts
// later: it is read from the records, and the records are gone.
func TestDeletedRequestIDIsFreeAfterARestart(t *testing.T) {
	earlier := newFixture(t)
	request := standIn("exit:0")
	request.RequestID = "r1"
	p := earlier.start(request)
	earlier.waitFinished(p.ID)
	if err := earlier.Delete(p.ID); err != nil {
		t.Fatal(err)
	}

	restarted := fixtureAt(t, earlier.root, "")
	again := standIn("exit:3")
	again.RequestID = "r1"
	requireExited(t, restarted.waitFinished(restarted.start(again).ID), 3)
}

// The age limit removes processes that finished longer ago than it allows,
// by the clock, and never one that has not finished.
func TestRemoveExpired(t *testing.T) {
	const limit = time.Hour
	f := fixtureWith(t, storeRoot(t), func(opts *Options) { opts.MaxAge = limit })
	finished := f.waitFinished(f.start(standIn("exit:0")).ID)
	running := f.start(standIn(f.gate().await()))
	f.waitRunning(running.ID)

	f.RemoveExpired(finished.FinishedAt.Add(limit))
	if _, err := f.Get(finished.ID); err != nil {
		t.Fatalf("a process exactly as old as the limit was removed: %v", err)
	}
	f.RemoveExpired(finished.FinishedAt.Add(limit + time.Second))
	if _, err := f.Get(finished.ID); !errors.Is(err, process.ErrNotFound) {
		t.Errorf("a process older than the limit is still there: %v", err)
	}
	// Far past the limit, but not finished.
	f.RemoveExpired(time.Now().Add(1000 * limit))
	if still, err := f.Get(running.ID); err != nil || still.Finished() {
		t.Errorf("the running process: %+v, %v; want it untouched", still, err)
	}
}

// Without an age limit nothing is removed by age. What an interrupted
// removal left behind is still cleared away.
func TestRemoveExpiredWithoutALimit(t *testing.T) {
	f := newFixture(t)
	finished := f.waitFinished(f.start(standIn("exit:0")).ID)
	halfRemoved := filepath.Join(f.root, "01ARYZ6S410000000000000000.removing")
	if err := os.MkdirAll(halfRemoved, 0o700); err != nil {
		t.Fatal(err)
	}

	f.RemoveExpired(time.Now().Add(100 * 365 * 24 * time.Hour))
	if _, err := f.Get(finished.ID); err != nil {
		t.Errorf("a process was removed by age although there is no limit: %v", err)
	}
	if _, err := os.Stat(halfRemoved); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("what a cut-short removal left is still there: %v", err)
	}
}
