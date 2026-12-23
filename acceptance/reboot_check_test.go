//go:build !acceptance_bundle

package acceptance

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bhilton/remote-agent/client"
)

// TestRebootSequence checks the one submission and the identity of each lookup.
func TestRebootSequence(t *testing.T) {
	covers(t, "QA-1", "REL-2", "ADR 0047")
	const info = `{"version":"0.0.0-dev","os":"linux","arch":"arm64","instance_id":"instance-a","started_at":"2026-01-01T00:00:00Z","developer_mode":false,"request_index_complete":true,"process_containment":"cgroup","process_containment_available":true,"process_cleanup_ready":true,"boot_mode":"normal"`
	const finished = rebootProcessPrefix + `"state":"finished","finished_at":"2026-01-01T00:00:03Z","outcome":"interrupted","detail":"lost","interrupt_reason":"reboot"}`
	for _, tc := range []struct {
		name           string
		calls, actions int
		want           string
	}{
		{"unknown assignment", 0, 0, "inconclusive"},
		{"no request ID", 0, 0, "infrastructure_error"},
		{"missing boot ID", 1, 0, "inconclusive"},
		{"missing cleanup", 1, 0, "inconclusive"},
		{"cleanup blocked", 1, 0, "infrastructure_error"},
		{"wrong version", 1, 0, "infrastructure_error"},
		{"redirect", 2, 0, "inconclusive"},
		{"duplicate", 2, 0, "infrastructure_error"},
		{"stale request", 2, 0, "infrastructure_error"},
		{"different lookup", 3, 0, "infrastructure_error"},
		{"missing confirmation evidence", 3, 1, "inconclusive"},
		{"partial lookup", 6, 1, "passed"},
		{"server error", 5, 1, "inconclusive"},
		{"truncated server error", 5, 1, "inconclusive"},
		{"stale process", 5, 1, "failed"},
		{"missing reason", 5, 1, "failed"},
		{"exit code", 5, 1, "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			c := simulatedReboot(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				if n == 2 {
					checkSubmittedInstance(t, r, "instance-a")
					if r.Method != "POST" || r.URL.Path != "/v1/processes" {
						t.Errorf("submission %s %s", r.Method, r.URL)
					}
				} else if r.Method != "GET" || ((n == 3 || n >= 5) && r.URL.RequestURI() != "/v1/processes/process-1") {
					t.Errorf("unexpected request %d: %s %s", n, r.Method, r.URL)
				}
				switch n {
				case 1:
					if tc.name == "missing boot ID" {
						fmt.Fprint(w, info+"}")
						return
					}
					body := info
					switch tc.name {
					case "missing cleanup":
						body = strings.Replace(body, `"process_cleanup_ready":true,`, "", 1)
					case "cleanup blocked":
						body = strings.Replace(body, `"process_cleanup_ready":true`, `"process_cleanup_ready":false`, 1)
					case "wrong version":
						body = strings.Replace(body, "0.0.0-dev", "other", 1)
					}
					fmt.Fprint(w, body+`,"boot_id":"a"}`)
				case 2:
					if tc.name == "redirect" {
						http.Redirect(w, r, "/v1/processes", 307)
						return
					}
					if tc.name != "duplicate" {
						w.WriteHeader(201)
					}
					body := rebootProcessPrefix + `"state":"accepted"}`
					if tc.name == "stale request" {
						body = strings.Replace(body, "request-1", "other", 1)
					}
					fmt.Fprint(w, body)
				case 3:
					body := rebootRunning
					if tc.name == "different lookup" {
						body = strings.Replace(body, "process-1", "other", 1)
					}
					fmt.Fprint(w, body)
				case 4:
					fmt.Fprint(w, info+`,"boot_id":"b"}`)
				default:
					switch tc.name {
					case "partial lookup":
						if n == 5 {
							w.Header().Set("Content-Length", "900")
							fmt.Fprint(w, rebootProcessPrefix)
							return
						}
					case "truncated server error":
						if n == 5 {
							w.Header().Set("Content-Length", "900")
							w.WriteHeader(500)
							fmt.Fprint(w, `{"error":{"code":"internal","message":"private diagnostic`)
							return
						}
					case "server error":
						w.WriteHeader(500)
						fmt.Fprint(w, `{"error":{"code":"internal","message":"private diagnostic"}}`)
						return
					case "stale process":
						fmt.Fprint(w, strings.Replace(finished, "process-1", "other", 1))
						return
					case "missing reason":
						fmt.Fprint(w, strings.Replace(finished, `,"interrupt_reason":"reboot"`, "", 1))
						return
					case "exit code":
						fmt.Fprint(w, strings.Replace(finished, `"state"`, `"exit_code":0,"state"`, 1))
						return
					}
					fmt.Fprint(w, finished)
				}
			}))
			if tc.name == "unknown assignment" {
				c.target = ""
			}
			if tc.name == "no request ID" {
				c.workload.RequestID = ""
			}
			actions := 0
			c.requestReboot = func(context.Context) (bool, error) {
				if calls.Load() != 3 {
					t.Fatal("action before running")
				}
				actions++
				return false, nil
			}
			c.confirm = func(context.Context) (rebootObservation, error) {
				evidence := "new kernel"
				if tc.name == "missing confirmation evidence" {
					evidence = ""
				}
				return rebootObservation{target: c.target, confirmed: true, representative: tc.name != "missing reason", evidence: evidence}, nil
			}
			got := c.run(caseContext(t))
			if tc.name == "stale process" && (got.process != "failed" || got.reason != "unverified") {
				t.Errorf("wrong process findings: %+v", got)
			}
			if got.classification != tc.want || int(calls.Load()) != tc.calls || actions != tc.actions {
				t.Fatalf("result %+v calls %d actions %d", got, calls.Load(), actions)
			}
			if tc.name == "server error" || tc.name == "truncated server error" {
				b, err := os.ReadFile(c.evidence)
				if err != nil || !strings.Contains(string(b), "HTTP 500") || strings.Contains(string(b), "private diagnostic") {
					t.Errorf("missing status, raw error in journal or read failed: %v", err)
				}
			}
		})
	}
}

func testJournal(t *testing.T) *rebootRun {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "run")
	if err != nil {
		t.Fatal(err)
	}
	return &rebootRun{file: f, start: time.Now(), request: time.Second}
}

// TestRebootBudget checks the action, confirmation and retries use one clock.
func TestRebootBudget(t *testing.T) {
	covers(t, "QA-1", "ADR 0047")
	synctest.Test(t, func(t *testing.T) {
		r := testJournal(t)
		defer r.finish()
		r.target = "assigned"
		ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
		defer cancel()
		r.requestReboot = func(ctx context.Context) (bool, error) { <-ctx.Done(); return false, ctx.Err() }
		r.confirm = func(ctx context.Context) (rebootObservation, error) {
			if time.Since(r.start) != time.Second {
				t.Fatal("action consumed recovery")
			}
			time.Sleep(time.Second)
			return rebootObservation{target: r.target, confirmed: true, evidence: "observed"}, nil
		}
		if _, ok := r.disrupt(ctx); !ok {
			t.Fatal("lost reply prevented confirmation")
		}
		last := time.Now()
		delay := time.Duration(0)
		_, ok := rebootRead(ctx, r, "lookup", true, func(context.Context) (*int, error) {
			elapsed := time.Since(last)
			if elapsed < delay*9/10 || elapsed > min(delay*11/10, 10*time.Second) {
				t.Fatalf("pause %s nominal %s", elapsed, delay)
			}
			last = time.Now()
			delay = min(10*time.Second, max(time.Second, 2*delay))
			return nil, io.ErrUnexpectedEOF
		})
		if ok || time.Since(r.start) != 40*time.Second || r.attempts < 7 {
			t.Fatalf("elapsed %s attempts %d", time.Since(r.start), r.attempts)
		}
	})
}

// TestRebootAbort checks cancellation and terminal failures stop the read.
func TestRebootAbort(t *testing.T) {
	covers(t, "QA-1", "ADR 0047")
	for _, err := range []error{context.Canceled, invalidReply, oversizedReply, &client.Error{StatusCode: 500}, &net.DNSError{IsNotFound: true}} {
		if transientRebootError(err) {
			t.Errorf("would retry %v", err)
		}
	}
	for _, err := range []error{io.EOF, &net.DNSError{IsTemporary: true}, context.DeadlineExceeded} {
		if !transientRebootError(err) {
			t.Errorf("would stop on %v", err)
		}
	}
	synctest.Test(t, func(t *testing.T) {
		r := testJournal(t)
		defer r.finish()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		time.AfterFunc(time.Millisecond, cancel)
		_, ok := rebootRead(ctx, r, "lookup", true, func(context.Context) (*int, error) { return nil, io.EOF })
		if ok || r.attempts != 1 || time.Since(r.start) != time.Millisecond {
			t.Fatal("pause ignored cancellation")
		}
	})
}

// TestRebootEvidenceFailure checks write and close errors survive a violation.
func TestRebootEvidenceFailure(t *testing.T) {
	covers(t, "QA-1", "ADR 0047")
	r := testJournal(t)
	if err := r.file.Close(); err != nil {
		t.Fatal(err)
	}
	if r.record("intent", map[string]any{}) || !errors.Is(r.result.evidenceErr, os.ErrClosed) {
		t.Fatal("missed write error")
	}
	r.result.identity = "failed"
	got := r.finish()
	if got.classification != "failed" || !strings.Contains(got.evidenceErr.Error(), "close ") {
		t.Fatalf("result %+v", got)
	}
}
