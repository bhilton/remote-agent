package tracker

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/internal/process"
)

// finishedWithRequestID starts a process under the request ID, lets it end
// and waits until its runner has gone, so that nothing but the test holds
// its directory.
func (f *fixture) finishedWithRequestID(requestID string) *process.Process {
	f.t.Helper()
	request := standIn("exit:0")
	request.RequestID = requestID
	p := f.start(request)
	f.waitFinished(p.ID)
	f.awaitRunnerEnd(p.ID)
	return p
}

// A removal has two steps: the directory gets a name that is no process,
// and then it is removed. When the second step fails, the process is gone
// all the same, so the removal has happened: the request ID is free and the
// rest is removed later.
//
// The request ID used to be freed only after both steps. A removal that
// failed in the second one left it pointing at a process that no longer
// existed, and every later start with it was answered "not found" until the
// agent restarted.
func TestRemovalThatCannotFinishStillFreesTheRequestID(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		// The test stops the second step with a directory that may not be
		// written to. Windows has no such permission, and an administrator
		// is not held by it.
		t.Skip("needs a directory that the test's own account cannot change")
	}
	f := newFixture(t)
	p := f.finishedWithRequestID("r1")
	held := filepath.Join(f.root, p.ID, "held")
	if err := os.Mkdir(held, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(held, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(held, 0o500); err != nil {
		t.Fatal(err)
	}
	leftover := filepath.Join(f.root, p.ID+".removing")
	release := func() {
		// Wherever the directory is by now.
		_ = os.Chmod(held, 0o700)
		_ = os.Chmod(filepath.Join(leftover, "held"), 0o700)
	}
	t.Cleanup(release)

	if err := f.Delete(p.ID); err != nil {
		t.Fatalf("Delete: %v, want the removal to count: no reader finds the process any more", err)
	}
	if _, err := f.Get(p.ID); !errors.Is(err, process.ErrNotFound) {
		t.Errorf("Get after the removal: %v, want ErrNotFound", err)
	}
	if _, err := os.Stat(leftover); err != nil {
		t.Fatalf("the test did not stop the second step: %v", err)
	}
	if log := f.log.String(); !strings.Contains(log, "cannot be removed yet") {
		t.Errorf("the log does not say that something is left: %s", log)
	}

	again := standIn("exit:3")
	again.RequestID = "r1"
	started, created, err := f.Start(again)
	if err != nil || !created {
		t.Fatalf("Start with the request ID of the removed process: created = %v, %v; want a new process", created, err)
	}
	f.started = append(f.started, started.ID)
	requireExited(t, f.waitFinished(started.ID), 3)

	// What is left goes with the next check of the age limit.
	release()
	f.RemoveExpired(time.Now())
	if _, err := os.Stat(leftover); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("what was left of the process is still there: %v", err)
	}
}

// A start request that carries the request ID of a process which is being
// removed gets the process or starts a new one. It never finds the request
// ID taken by a process that is gone.
//
// The process directory is made large, so that removing it takes long
// enough for the requests to arrive in the middle.
func TestStartWhileTheProcessOfItsRequestIDIsRemoved(t *testing.T) {
	f := newFixture(t)
	p := f.finishedWithRequestID("r1")
	bulk := filepath.Join(f.root, p.ID, "bulk")
	if err := os.Mkdir(bulk, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := range 3000 {
		if err := os.WriteFile(filepath.Join(bulk, fmt.Sprintf("file-%04d", i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	const starters = 4
	var (
		group   sync.WaitGroup
		mu      sync.Mutex
		created = map[string]bool{}
		failed  []error
	)
	running := make(chan struct{}, starters)
	for range starters {
		group.Go(func() {
			announced := false
			deadline := time.Now().Add(testTimeout)
			for time.Now().Before(deadline) {
				request := standIn("exit:0")
				request.RequestID = "r1"
				got, isNew, err := f.Start(request)
				if !announced {
					running <- struct{}{}
					announced = true
				}
				mu.Lock()
				if err != nil {
					failed = append(failed, err)
				} else if isNew {
					created[got.ID] = true
				}
				mu.Unlock()
				if err != nil || got.ID != p.ID {
					return
				}
			}
		})
	}
	for range starters {
		<-running
	}
	if err := f.Delete(p.ID); err != nil {
		t.Errorf("Delete: %v", err)
	}
	group.Wait()

	for id := range created {
		f.started = append(f.started, id)
	}
	for _, err := range failed {
		t.Errorf("Start with the request ID while its process was removed: %v", err)
	}
	if len(created) != 1 {
		t.Errorf("the request ID started %d processes, want one", len(created))
	}
}

// An unreadable stop request prevents loading even a finished process.
// Neither removal path may free its request ID or obscure its outcome.
func TestUnreadableStopRetainsRequestID(t *testing.T) {
	earlier := newFixture(t)
	p := earlier.finishedWithRequestID("r1")
	dir := earlier.store.Dir(p.ID)
	stop := filepath.Join(string(dir), "control", "stop.json")
	if err := os.MkdirAll(filepath.Dir(stop), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stop, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}

	f := fixtureWith(t, earlier.root, func(opts *Options) { opts.MaxAge = time.Hour })
	if err := f.Delete(p.ID); err == nil || !strings.Contains(err.Error(), "stop.json") {
		t.Errorf("Delete: %v, want the stop record error", err)
	}
	f.RemoveExpired(time.Now().Add(2 * time.Hour))
	if _, err := dir.ReadRequest(); err != nil {
		t.Fatalf("lost the retained request: %v", err)
	}
	if dir.HasVerdict() {
		t.Error("agent gave an unreadable process a verdict")
	}

	changed := standIn("exit:1")
	changed.RequestID = p.RequestID
	again, created, err := f.Start(changed)
	if created {
		f.started = append(f.started, again.ID)
	}
	if created || !errors.Is(err, ErrRequestIDReused) {
		t.Errorf("changed request: created %v, %v, want ErrRequestIDReused", created, err)
	}
}
