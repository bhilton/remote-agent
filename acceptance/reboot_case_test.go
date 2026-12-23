//go:build !acceptance_bundle

package acceptance

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

const rebootProcessPrefix = `{"id":"process-1","request_id":"request-1","accepted_at":"2026-01-01T00:00:00Z","capture":{},"labels":{},"grace_seconds":10,"leftover_children":"stop","leftover_children_stopped":0,`
const rebootRunning = rebootProcessPrefix + `"state":"running"}`

func checkSubmittedInstance(t *testing.T, r *http.Request, want string) client.StartRequest {
	t.Helper()
	var req client.StartRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		t.Errorf("decode submission: %v", err)
	} else if req.ExpectedInstanceID != want {
		t.Errorf("expected_instance_id = %q, want %q", req.ExpectedInstanceID, want)
	}
	return req
}

// TestRebootController checks decisions against simulated evidence. No guest is rebooted.
func TestRebootController(t *testing.T) {
	covers(t, "QA-1", "PLAT-1", "REL-2", "ADR 0022", "ADR 0023", "ADR 0029", "ADR 0047")
	for _, tc := range []struct {
		name, want string
	}{
		{"confirmed", "passed"},
		{"lost acknowledgement", "passed"},
		{"running", "failed"},
		{"unchanged", "failed"},
		{"unavailable", "passed"},
		{"intervening restart", "inconclusive"},
		{"rejected", "infrastructure_error"},
		{"unconfirmed", "inconclusive"},
		{"uncertain assignment", "inconclusive"},
		{"reassigned", "infrastructure_error"},
		{"missing record", "inconclusive"},
		{"invalid schema", "failed"},
		{"never returns", "inconclusive"},
		{"wrong reason", "failed"},
		{"unchanged then missing", "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			var confirmed atomic.Bool
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				n := calls.Add(1)
				if n > 2 && !confirmed.Load() {
					t.Error("contacted target without independent confirmation and continuity")
				}
				switch {
				case (n == 1 || n == 3) && r.Method == "GET" && r.URL.Path == "/v1/agent":
					id := `"boot-a"`
					if n == 3 {
						id = `"boot-b"`
						switch tc.name {
						case "never returns":
							<-r.Context().Done()
							return
						case "unchanged", "unchanged then missing":
							id = `"boot-a"`
						case "unavailable":
							id = `""`
						case "invalid schema":
							id = "null"
						}
					}
					fmt.Fprintf(w, `{"version":"0.0.0-dev","os":"linux","arch":"arm64","instance_id":"instance-%d","started_at":"2026-01-01T00:00:0%dZ","developer_mode":false,"request_index_complete":true,"process_containment":"cgroup","process_containment_available":true,"process_cleanup_ready":true,"boot_id":%s,"boot_mode":"normal"}`, n, n, id)
				case n == 2 && r.Method == "POST" && r.URL.Path == "/v1/processes":
					start := checkSubmittedInstance(t, r, "instance-1")
					if start.RequestID != "request-1" || len(start.Argv) == 0 {
						t.Errorf("invalid submission %+v", start)
					}
					w.WriteHeader(201)
					fmt.Fprint(w, rebootRunning)
				case n == 4 && r.Method == "GET" && r.URL.RequestURI() == "/v1/processes/process-1":
					switch tc.name {
					case "running":
						fmt.Fprint(w, rebootRunning)
						return
					case "missing record", "unchanged then missing":
						w.WriteHeader(404)
						fmt.Fprint(w, `{"error":{"code":"process_not_found","message":"missing"}}`)
						return
					}
					reason := "reboot"
					if tc.name == "wrong reason" || tc.name == "unchanged" || tc.name == "unavailable" || tc.name == "intervening restart" {
						reason = "runner_lost"
					}
					fmt.Fprintf(w, `%s"state":"finished","finished_at":"2026-01-01T00:00:03Z","outcome":"interrupted","interrupt_reason":%q,"detail":"interrupted"}`, rebootProcessPrefix, reason)
				default:
					t.Errorf("unexpected request %d: %s %s", n, r.Method, r.URL)
					w.WriteHeader(400)
				}
			})
			c := simulatedReboot(t, handler)
			if tc.name == "never returns" {
				c.recovery = 500 * time.Millisecond
				c.request = time.Second
			}
			actions := 0
			var deadline time.Time
			c.requestReboot = func(ctx context.Context) (bool, error) {
				actions++
				deadline, _ = ctx.Deadline()
				if deadline.IsZero() {
					t.Error("unbounded action")
				}
				checkRebootJournal(t, c, nil, false)
				switch tc.name {
				case "rejected":
					return true, errors.New("action rejected")
				case "lost acknowledgement":
					return false, errors.New("reply lost")
				}
				return false, nil
			}
			c.confirm = func(ctx context.Context) (rebootObservation, error) {
				// The action may time out early to leave time for confirmation.
				if d, ok := ctx.Deadline(); !ok || d.Before(deadline) || (tc.name == "never returns" && !d.Equal(deadline)) {
					t.Fatal("confirmation reset the deadline")
				}
				if actions != 1 || tc.name == "rejected" {
					t.Fatal("unexpected confirmation")
				}
				o := rebootObservation{confirmed: true, target: c.target, representative: true, evidence: "observed new kernel"}
				switch tc.name {
				case "unconfirmed":
					return rebootObservation{}, nil
				case "uncertain assignment":
					o.target = ""
				case "reassigned":
					o.target = "other"
				case "intervening restart":
					o.representative = false
				}
				confirmed.Store(o.target == c.target)
				return o, nil
			}
			ctx, cancel := context.WithTimeout(caseContext(t), 10*time.Second)
			defer cancel()
			got := c.run(ctx)
			if got.classification != tc.want || got.evidence != c.evidence || actions != 1 {
				t.Fatalf("got %+v, actions %d, want %s and one action", got, actions, tc.want)
			}
			checkRebootJournal(t, c, &got, confirmed.Load())
			if confirmed.Load() {
				if tc.name == "never returns" {
					if time.Now().Before(deadline) || ctx.Err() != nil || calls.Load() != 3 {
						t.Errorf("guest loss: deadline %s, parent %v, calls %d", deadline, ctx.Err(), calls.Load())
					}
				} else if tc.name != "invalid schema" && calls.Load() != 4 {
					t.Errorf("got %d calls, want 4", calls.Load())
				}
			} else if calls.Load() != 2 {
				t.Errorf("got %d calls, want 2", calls.Load())
			}
			if tc.name == "intervening restart" && got.reason != "unverified" {
				t.Errorf("reason = %q", got.reason)
			}
			if tc.name == "unchanged" && (got.identity != "failed" || got.process != "passed") {
				t.Errorf("findings = %+v", got)
			}
		})
	}
}

func (s *tlsSetup) serverConfig(t *testing.T, leaf *certificate) *tls.Config {
	t.Helper()
	pair, err := tls.X509KeyPair(leaf.PEM, leaf.KeyPEM)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(s.clientCA.PEM) {
		t.Fatal("invalid client CA")
	}
	return &tls.Config{Certificates: []tls.Certificate{pair}, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: roots}
}

func simulatedReboot(t *testing.T, h http.Handler) rebootCase {
	t.Helper()
	s := provision(t)
	srv := httptest.NewUnstartedServer(h)
	srv.TLS = s.serverConfig(t, s.agent)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return rebootCase{url: srv.URL, tls: s.config(t), revision: "fixture-revision", target: "assigned-target", evidence: filepath.Join(t.TempDir(), "case.jsonl"), workload: client.StartRequest{RequestID: "request-1", Argv: []string{"controlled-workload"}}}
}

func readRebootJournal(t *testing.T, path, countedEvent string) (map[string]map[string]any, string, int) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	events := make(map[string]map[string]any)
	var last string
	count := 0
	for line := range strings.Lines(string(b)) {
		var fields map[string]any
		if err := json.Unmarshal([]byte(line), &fields); err != nil || !strings.HasSuffix(line, "\n") {
			t.Fatalf("incomplete observation %q", line)
		}
		last, _ = fields["event"].(string)
		if last == "" {
			t.Fatalf("missing event in %q", line)
		}
		if last == countedEvent {
			count++
		}
		events[last] = fields
	}
	return events, last, count
}

func checkRebootJournal(t *testing.T, c rebootCase, result *rebootResult, confirmed bool) {
	t.Helper()
	events, last, requests := readRebootJournal(t, c.evidence, "request")
	check := func(event string, want map[string]any) {
		t.Helper()
		for key, v := range want {
			if got := events[event][key]; got != v {
				t.Errorf("%s.%s = %v, want %v", event, key, got, v)
			}
		}
	}
	check("case", map[string]any{
		"case": "full reboot", "simulated": true, "revision": c.revision, "target": c.target,
		"request_id": "request-1", "expected": "finished, interrupted, boot ID changed when available",
	})
	check("initial", map[string]any{"boot_id": "boot-a"})
	check("workload", map[string]any{"process_id": "process-1", "request_id": "request-1", "state": "running", "created": true})
	check("disruption_requested", map[string]any{"action": "full reboot"})
	if result == nil {
		if last != "disruption_requested" {
			t.Errorf("last event before action = %q", last)
		}
		return
	}
	if confirmed {
		check("confirmation", map[string]any{"confirmed": true, "target": c.target, "evidence": "observed new kernel"})
	}
	if last != "result" {
		t.Errorf("last event = %q, want result", last)
	}
	check("result", map[string]any{
		"classification": result.classification, "identity": result.identity,
		"process": result.process, "reason": result.reason,
		"attempts": float64(requests),
	})
}

// Existing evidence may be the only account of an earlier disruption.
func TestRebootPreservesExistingEvidence(t *testing.T) {
	covers(t, "QA-1", "ADR 0047")
	c := simulatedReboot(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("requested work before securing evidence file") }))
	c.requestReboot = func(context.Context) (bool, error) { t.Fatal("disrupted without evidence"); return false, nil }
	if err := os.WriteFile(c.evidence, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	got := c.run(caseContext(t))
	if b, err := os.ReadFile(c.evidence); err != nil || string(b) != "original" || got.evidenceErr == nil || got.classification != "infrastructure_error" {
		t.Fatalf("evidence %q, %v, result %+v", b, err, got)
	}
}
