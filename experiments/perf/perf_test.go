package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
	"github.com/bhilton/remote-agent/internal/process"
	"github.com/bhilton/remote-agent/internal/state"
)

func TestSummaries(t *testing.T) {
	var samples []float64
	for i := 100; i > 0; i-- {
		samples = append(samples, float64(i))
	}
	if got := summarize(samples); got != (summary{100, 1, 50.5, 95, 100}) || samples[0] != 100 {
		t.Fatalf("got %+v, first observation %g", got, samples[0])
	}
	if got := summarize([]float64{0, 7, 2, 3, 1}); got != (summary{5, 0, 2, 7, 7}) {
		t.Fatalf("got %+v", got)
	}
}

func TestCommandObservations(t *testing.T) {
	now := time.Now()
	started := now.Add(time.Millisecond)
	code := int64(0)
	p := client.Process{State: client.StateFinished, Outcome: client.OutcomeExited, ExitCode: &code, AcceptedAt: now, StartedAt: &started,
		Stdout: &client.CapturedOutput{Size: 2, Data: []byte("ok")}, Stderr: &client.CapturedOutput{Size: 2, Data: []byte("ok")}}
	// The wall interval can exceed the elapsed interval by a fraction of a millisecond.
	if got, err := checkCommand(&p, true, time.Millisecond/2); err != nil || got != time.Millisecond {
		t.Fatalf("%v, %v", got, err)
	}
	if _, err := checkCommand(&p, false, time.Second); err == nil {
		t.Error("accepted a repeated start")
	}
	for name, alter := range map[string]func(*client.Process){
		"unfinished":     func(p *client.Process) { p.State = client.StateRunning },
		"stopped":        func(p *client.Process) { p.Outcome = client.OutcomeStopped },
		"exit code":      func(p *client.Process) { code := int64(1); p.ExitCode = &code },
		"missing status": func(p *client.Process) { p.ExitCode = nil },
		"missing stream": func(p *client.Process) { p.Stderr = nil },
		"wrong bytes":    func(p *client.Process) { p.Stdout = &client.CapturedOutput{Size: 2, Data: []byte("no")} },
		"truncated":      func(p *client.Process) { p.Stderr = &client.CapturedOutput{Size: 2, Data: []byte("ok"), More: true} },
		"missing start":  func(p *client.Process) { p.StartedAt = nil },
		"negative":       func(p *client.Process) { p.AcceptedAt = started.Add(time.Millisecond) },
		"too late":       func(p *client.Process) { p.AcceptedAt = now.Add(-time.Second) },
	} {
		got := p
		alter(&got)
		if _, err := checkCommand(&got, true, time.Millisecond); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestFinishedRecordAndPage(t *testing.T) {
	store := process.NewStore(t.TempDir())
	var generator process.IDs
	now := time.Now().UTC()
	id := generator.Next(now)
	if err := finishedRecord(store, id, now); err != nil {
		t.Fatal(err)
	}
	dir := store.Dir(id)
	for _, path := range []string{dir.StdoutFile(), dir.StderrFile()} {
		if data, err := os.ReadFile(path); err != nil || len(data) != 0 {
			t.Errorf("expected empty capture %s, got %d bytes, %v", path, len(data), err)
		}
	}
	p, err := store.Load(id)
	if err != nil || !p.Finished() || p.Outcome != process.OutcomeExited || p.ExitCode == nil || *p.ExitCode != 0 || p.StartedAt.IsZero() {
		t.Fatalf("record %+v, %v", p, err)
	}
	ids := []string{id, generator.Next(now)}
	page := &client.ProcessPage{Next: id}
	if err := checkPage(page, ids, 0, 1); err != nil {
		t.Fatal(err)
	}
	if err := checkPage(page, ids, 1, 1); err == nil {
		t.Error("accepted missing record")
	}
	if err := checkPage(page, ids, 0, 2); err == nil {
		t.Error("accepted continuation at end")
	}
	page.Next = ""
	if err := checkPage(page, ids, 0, 1); err == nil {
		t.Error("accepted missing continuation after filter")
	}
}

func TestRunnerPID(t *testing.T) {
	a := agent{layout: state.NewLayout(t.TempDir())}
	p := &client.Process{ID: "test", PID: 7, State: client.StateRunning}
	dir := filepath.Join(a.layout.ProcessesDir(), p.ID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	journal, err := process.OpenJournal(process.Dir(dir))
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(journal.Append(process.Started(time.Now(), p.PID, 42)), journal.Close()); err != nil {
		t.Fatal(err)
	}
	if pid, err := runnerPID(t.Context(), a, p); err != nil || pid != 42 {
		t.Fatalf("PID %d, %v", pid, err)
	}
	p.PID++
	if _, err := runnerPID(t.Context(), a, p); err == nil {
		t.Fatal("accepted unrelated command")
	}
}

func TestResourceWindows(t *testing.T) {
	before := counters{time.Second, 100}
	after := counters{3 * time.Second, 200}
	if got, err := usage(before, after, 25*time.Second); err != nil || got != (window{25000, 2000, 8, 200}) {
		t.Fatalf("%+v, %v", got, err)
	}
	if _, err := usage(after, before, time.Second); err == nil {
		t.Error("accepted decreasing CPU time")
	}
	if _, err := usage(before, after, 0); err == nil {
		t.Error("accepted zero interval")
	}
	if runtime.GOOS == "linux" || runtime.GOOS == "windows" {
		if c, err := readCounters(os.Getpid()); err != nil || c.resident <= 0 || c.cpu < 0 {
			t.Fatalf("self counters %+v, %v", c, err)
		}
	}
}

func serving(t *testing.T, handler http.HandlerFunc) agent {
	t.Helper()
	s := httptest.NewServer(handler)
	t.Cleanup(s.Close)
	c, err := client.New(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	return agent{Client: c}
}

func TestQuietFollow(t *testing.T) {
	for _, event := range []string{"found", "error", "removed"} {
		a := serving(t, func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, "{\"event\":%q,\"path\":\"log\"}\n{\"event\":\"cursor\"}\n", event)
		})
		stream, err := a.Follow(t.Context(), client.FollowOptions{Paths: []string{"*.log"}})
		if err != nil {
			t.Fatal(err)
		}
		pending := map[string]bool{"log": true}
		err = nextQuietBatch(stream, pending)
		if (event == "found") != (err == nil) || (event == "found") != (len(pending) == 0) {
			t.Errorf("%s: %v, %v", event, pending, err)
		}
		if err := nextQuietBatch(stream, pending); !errors.Is(err, io.EOF) {
			t.Errorf("early end: %v", err)
		}
		stream.Close()
	}
}

func TestTransferValidation(t *testing.T) {
	source := filepath.Join(t.TempDir(), "data")
	digest, err := prepare(source, 8)
	if err != nil {
		t.Fatal(err)
	}
	a := serving(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			io.WriteString(w, "short")
			return
		}
		io.Copy(io.Discard, r.Body)
		io.WriteString(w, `{"size":8,"sha256":"wrong"}`)
	})
	if _, err := receive(t.Context(), a, source, 8, io.Discard); err == nil {
		t.Error("accepted short download")
	}
	if _, err := send(t.Context(), a, source, "target", 8, digest, true); err == nil {
		t.Error("accepted wrong upload digest")
	}
}

func TestSleeperCleanup(t *testing.T) {
	deleted := make(chan struct{}, 1)
	a := serving(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			deleted <- struct{}{}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		io.WriteString(w, `{"state":"finished","outcome":"stopped"}`)
	})
	if err := stop(t.Context(), a, "sleeper"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-deleted:
	default:
		t.Fatal("returned before requesting removal of the stopped process")
	}
}
