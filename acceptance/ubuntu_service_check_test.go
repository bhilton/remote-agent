//go:build !acceptance_bundle

package acceptance

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestBootServiceDiscovery refuses the old invocation, or a new service
// whose main process does not own this state.
func TestBootServiceDiscovery(t *testing.T) {
	covers(t, "REL-3", "ADR 0048", "ADR 0049")
	const invocation = "0123456789abcdef0123456789abcdef"
	for _, stale := range []bool{true, false} {
		r := &rehearsal{rebootRun: testJournal(t)}
		defer r.file.Close()
		if stale {
			r.invocation = invocation
		}
		var probes int
		r.ssh = func(_ context.Context, script string, _ io.Reader) (string, error) {
			probes++
			if strings.Contains(script, "InvocationID --value") {
				return "1 127.0.0.1:12345\n" + invocation + "\n" + `{"pid":1,"address":"127.0.0.1:12345","started_at":"2026-01-01T00:00:00Z"}`, nil
			}
			if !strings.Contains(script, "1 FLOCK WRITE") {
				t.Fatal("missing independent lock check")
			}
			return "", errors.New("wrong owner")
		}
		if _, err := r.bootListener(t.Context()); err == nil || probes != 1 && stale || probes != 2 && !stale {
			t.Fatalf("stale %v probes %d error %v", stale, probes, err)
		}
	}
}

// TestBootSubmissionSafety exercises failure paths without ever selecting a guest.
func TestBootSubmissionSafety(t *testing.T) {
	covers(t, "QA-1", "PROC-2", "ADR 0048", "ADR 0051")
	for _, scenario := range []string{"missing", "ambiguous", "journal", "trust", "unconfirmed", "unavailable"} {
		t.Run(scenario, func(t *testing.T) {
			r := &rehearsal{rebootRun: testJournal(t), created: true}
			defer r.file.Close()
			r.ssh = func(context.Context, string, io.Reader) (string, error) {
				t.Fatal("unexpected guest mutation")
				return "", nil
			}
			var posts, gets atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
				if q.Method == http.MethodPost {
					checkSubmittedInstance(t, q, "initial")
					posts.Add(1)
					panic(http.ErrAbortHandler)
				}
				gets.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `{"error":{"code":"process_not_found","message":"missing"}}`)
			}))
			defer srv.Close()
			var err error
			r.url = srv.URL
			r.api, err = r.newClient()
			if err != nil {
				t.Fatal(err)
			}
			var wantPosts, wantGets int32
			switch scenario {
			case "trust", "unconfirmed":
				r.untrusted = scenario == "trust"
				r.disrupted = true
				err = r.cleanBootUnit(t.Context())
			case "missing":
				wantGets = 1
				r.result.classification = "inconclusive"
				_, err = r.checkBootWork(t.Context(), "original", "replacement", true)
				if res := r.finish(); res.classification != "inconclusive" {
					t.Fatalf("404 verdict %s", res.classification)
				}
			case "unavailable":
				_, err = r.checkBootWork(t.Context(), "", "initial", false)
			case "ambiguous", "journal":
				if scenario == "journal" {
					r.file.Close()
				} else {
					wantPosts = 1
				}
				_, err = r.checkBootWork(t.Context(), "", "initial", true)
			}
			if err == nil || posts.Load() != wantPosts || gets.Load() != wantGets {
				t.Fatalf("error %v posts %d gets %d", err, posts.Load(), gets.Load())
			}
		})
	}
}

// TestBootStalePort simulates PID reuse before publication of the new port.
func TestBootStalePort(t *testing.T) {
	covers(t, "REL-3", "ADR 0048")
	r := &rehearsal{rebootRun: testJournal(t)}
	defer r.file.Close()
	probes := 0
	r.ssh = func(_ context.Context, script string, _ io.Reader) (string, error) {
		if !strings.Contains(script, "InvocationID --value") {
			return "", nil
		}
		probes++
		port := 12345
		if probes == 1 {
			port = 23456
		}
		return fmt.Sprintf("1 127.0.0.1:12345\n0123456789abcdef0123456789abcdef\n"+`{"pid":1,"address":"127.0.0.1:%d","started_at":"2026-01-01T00:00:00Z"}`, port), nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	listen, err := r.bootListener(ctx)
	if err != nil || probes != 2 || listen.Address != "127.0.0.1:12345" {
		t.Fatalf("listener %v probes %d error %v", listen, probes, err)
	}
}

// TestBootRecovery checks lookup, repeat and fresh work against validated responses.
func TestBootRecovery(t *testing.T) {
	covers(t, "PROC-2", "REL-3", "ADR 0048", "ADR 0051")
	const retained = rebootProcessPrefix + `"state":"finished","finished_at":"2026-01-01T00:00:03Z","outcome":"exited","exit_code":6,"stdout":{"size":8,"data":"cmV0YWluZWQ=","more":false}}`
	for _, scenario := range []string{"success", "malformed", "conflict", "output", "unavailable"} {
		t.Run(scenario, func(t *testing.T) {
			r := &rehearsal{rebootRun: testJournal(t), confirmed: true}
			r.workload.RequestID = "request-1"
			r.workload.ExpectedInstanceID = "initial"
			r.result.classification = "inconclusive"
			markers := 0
			r.ssh = func(_ context.Context, script string, _ io.Reader) (string, error) {
				if strings.Contains(script, "$d/runs") {
					markers++
					return "run", nil
				}
				return "", nil
			}
			var posts atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if q.Method == http.MethodGet {
					if scenario == "output" {
						fmt.Fprint(w, strings.Replace(retained, "cmV0YWluZWQ=", "d3JvbmdvbmU=", 1))
						return
					}
					fmt.Fprint(w, retained)
					return
				}
				if posts.Add(1) == 1 {
					checkSubmittedInstance(t, q, "initial")
					switch scenario {
					case "malformed":
						fmt.Fprint(w, `{}`)
					case "conflict":
						w.WriteHeader(409)
						fmt.Fprint(w, `{"error":{"code":"request_id_reused","message":"conflict"}}`)
					default:
						fmt.Fprint(w, retained)
					}
					return
				}
				request := checkSubmittedInstance(t, q, "replacement")
				w.WriteHeader(201)
				fmt.Fprint(w, strings.NewReplacer("process-1", "process-2", "request-1", request.RequestID, `"exit_code":6`, `"exit_code":0`).Replace(retained))
			}))
			defer srv.Close()
			r.url = srv.URL
			var err error
			r.api, err = r.newClient()
			if err != nil {
				t.Fatal(err)
			}
			id, err := r.checkBootWork(t.Context(), "process-1", "replacement", scenario != "unavailable")
			res := r.finish()
			if scenario == "unavailable" {
				if err == nil || posts.Load() != 1 || markers != 2 {
					t.Fatalf("expected lookup and repeat only, posts %d markers %d err %v", posts.Load(), markers, err)
				}
				return
			}
			if scenario == "success" {
				if err != nil || id != "process-1" || posts.Load() != 2 || markers != 2 {
					t.Fatalf("id %q posts %d markers %d err %v", id, posts.Load(), markers, err)
				}
				return
			}
			if err == nil || res.classification != "failed" {
				t.Fatalf("verdict %s error %v", res.classification, err)
			}
			if scenario == "output" {
				data, e := os.ReadFile(r.file.Name())
				if e != nil || posts.Load() != 0 || !strings.Contains(string(data), "wrongone") || !strings.Contains(string(data), "exited") {
					t.Fatalf("missing evidence %s err %v", data, e)
				}
			} else if posts.Load() != 1 {
				t.Fatalf("posts %d", posts.Load())
			}
		})
	}
}

// TestBootDrain checks the guest's shell guard against an unreadable cgroup.
func TestBootDrain(t *testing.T) {
	covers(t, "QA-1", "ADR 0048")
	if runtime.GOOS == "windows" {
		t.Skip("requires sh")
	}
	group := t.TempDir() + "/boot.service"
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	run := func() error { return exec.CommandContext(ctx, "sh", "-eu", "-c", bootDrain, "sh", group).Run() }
	if err := run(); err != nil {
		t.Fatalf("absent group: %v", err)
	}
	if err := os.Mkdir(group, 0700); err != nil {
		t.Fatal(err)
	}
	if run() == nil {
		t.Fatal("missing events file mistaken for empty group")
	}
	if err := os.WriteFile(group+"/cgroup.events", []byte("populated 0\nfrozen 0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run(); err != nil {
		t.Fatalf("empty group: %v", err)
	}
}
