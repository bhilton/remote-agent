package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func options(t *testing.T) prepareOptions {
	t.Helper()
	url, digest := stageFixture(t)
	return prepareOptions{Attempt: "attempt", Workspace: filepath.Join(t.TempDir(), "fresh"), Manifest: url, Digest: digest, Timeout: 10 * time.Second}
}

func TestPrepareRequiresFreshWorkspace(t *testing.T) {
	p := options(t)
	noop := func(context.Context, *exec.Cmd) error { return nil }
	type result struct {
		id  string
		err error
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	for _, id := range []string{"one", "two"} {
		go func(p prepareOptions) {
			<-start
			p.Attempt = id
			results <- result{id, p.prepare(t.Context(), noop)}
		}(p)
	}
	close(start)
	winner, loser := <-results, <-results
	if winner.err != nil {
		winner, loser = loser, winner
	}
	if winner.err != nil || !errors.Is(loser.err, os.ErrExist) {
		t.Fatalf("winner %v loser %v", winner.err, loser.err)
	}
	if err := p.prepare(t.Context(), noop); !errors.Is(err, os.ErrExist) {
		t.Fatalf("reused workspace: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(p.Workspace, "ready.json"))
	var record ready
	if err != nil || json.Unmarshal(data, &record) != nil || record.Attempt != winner.id || record.Digest != p.Digest || record.Entry != "project/plugin.py" {
		t.Fatalf("lost winner: %s %v", data, err)
	}
}

func TestPrepareFailure(t *testing.T) {
	for _, tc := range []struct {
		name string
		stop int
	}{
		{"preflight", 1}, {"sync", 2}, {"imports", 3}, {"canceled before publication", 3}, {"failed publication", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := options(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			err := p.prepare(ctx, func(ctx context.Context, _ *exec.Cmd) error {
				if _, ok := ctx.Deadline(); !ok {
					t.Fatal("installer has no deadline")
				}
				calls++
				if calls != tc.stop {
					return nil
				}
				switch tc.name {
				case "canceled before publication":
					cancel()
					return nil
				case "failed publication":
					if err := os.Mkdir(filepath.Join(p.Workspace, "ready.tmp"), 0700); err != nil {
						t.Fatal(err)
					}
					return nil
				default:
					return errors.New("installer failed")
				}
			})
			if err == nil || calls != tc.stop {
				t.Fatalf("got %d calls, error %v", calls, err)
			}
			if _, err := os.Stat(filepath.Join(p.Workspace, "ready.json")); !os.IsNotExist(err) {
				t.Fatalf("unexpected readiness: %v", err)
			}
			if err := p.prepare(t.Context(), nil); !errors.Is(err, os.ErrExist) {
				t.Fatalf("stale workspace: %v", err)
			}
		})
	}
}

func TestPrepareInvalidInput(t *testing.T) {
	for name, change := range map[string]func(*prepareOptions){
		"attempt":  func(p *prepareOptions) { p.Attempt = "../id" },
		"digest":   func(p *prepareOptions) { p.Digest = strings.Repeat("X", 64) },
		"relative": func(p *prepareOptions) { p.Workspace = "relative" },
		"timeout":  func(p *prepareOptions) { p.Timeout = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			p := options(t)
			change(&p)
			if err := p.prepare(t.Context(), nil); err == nil {
				t.Fatal("unexpected success")
			}
			if _, err := os.Stat(p.Workspace); !os.IsNotExist(err) {
				t.Fatalf("unexpected workspace %v", err)
			}
		})
	}
}

func TestPrepareDeadlineDuringDownload(t *testing.T) {
	// A stalled origin must not consume the outer owner's cleanup budget.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	p := options(t)
	p.Manifest = server.URL
	p.Timeout = 100 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err := p.prepare(ctx, nil)
	if !errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
		t.Fatalf("phase deadline not enforced: %v", err)
	}
	if _, err := os.Stat(filepath.Join(p.Workspace, "ready.json")); !os.IsNotExist(err) {
		t.Fatalf("unexpected readiness: %v", err)
	}
}
