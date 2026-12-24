//go:build !acceptance_bundle

package acceptance

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bhilton/remote-agent/acceptance/limavm"
	"github.com/bhilton/remote-agent/client"
)

// TestRescueEvidenceTransport requires a documented, bounded binary file response.
func TestRescueEvidenceTransport(t *testing.T) {
	covers(t, "QA-1", "ADR 0047")
	api, err := loadAPIDocument()
	if err != nil {
		t.Fatal(err)
	}
	const path = "/v1/files/content"
	for _, tc := range []struct {
		path, media, body string
		want              error
	}{
		{path, byteStream, "evidence\n", nil},
		{path, "text/plain", "evidence\n", invalidReply},
		{"/v1/agent", byteStream, "evidence\n", invalidReply},
		{path, byteStream, strings.Repeat("x", 1<<20+1), oversizedReply},
	} {
		tr := rebootTransport{api, streamTransport(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {tc.media}}, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
		})}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://localhost"+tc.path+"?path=/log", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := tr.RoundTrip(req)
		if resp != nil {
			resp.Body.Close()
		}
		if !errors.Is(err, tc.want) {
			t.Errorf("%s %s: got %v, want %v", tc.path, tc.media, err, tc.want)
		}
	}
}

// TestRescueAdmission checks the service identity before authorizing any work.
func TestRescueAdmission(t *testing.T) {
	covers(t, "PLAT-4", "REL-3", "OPS-4", "ADR 0053")
	r := &rescueRun{rehearsal: &rehearsal{dir: "/normal", kernel: "boot"}}
	normal := client.AgentInfo{Version: "0.0.0-dev", BootMode: "normal", BootID: "linux:boot", OSDistribution: "ubuntu", OSVersion: "24.04",
		StateDir: "/normal/state", User: "root", Elevated: new(true), InstanceID: "original", ProcessContainment: client.ContainmentCgroup, ProcessContainmentAvailable: true, ProcessCleanupReady: true}
	// All invalid observations retain the same instance. Only a valid one can
	// consume it, and a later invocation must present a new ID.
	for name, mutate := range map[string]func(*client.AgentInfo){
		"premature recovery": func(a *client.AgentInfo) { a.RequestIndexComplete = true },
		"wrong mode":         func(a *client.AgentInfo) { a.BootMode = "recovery" },
		"wrong state":        func(a *client.AgentInfo) { a.StateDir = "/recovery/state" },
		"wrong boot":         func(a *client.AgentInfo) { a.BootID = "other" },
		"cleanup incomplete": func(a *client.AgentInfo) { a.ProcessCleanupReady = false },
		"weaker containment": func(a *client.AgentInfo) { a.ProcessContainment = client.ContainmentProcessGroup },
	} {
		bad := normal
		mutate(&bad)
		if r.checkRescueAgent(&bad, "normal", false) == nil {
			t.Errorf("accepted %s", name)
		}
	}
	if err := r.checkRescueAgent(&normal, "normal", false); err != nil {
		t.Fatal(err)
	}
	if r.checkRescueAgent(&normal, "normal", false) == nil {
		t.Fatal("reused instance accepted")
	}
}

// TestRescueWork checks responses that could otherwise hide a duplicate
// execution or loss of evidence during recovery.
func TestRescueWork(t *testing.T) {
	covers(t, "PROC-2", "REL-4", "ADR 0053")
	for _, scenario := range []string{"valid", "accepted", "changed log", "missing log", "missing record", "internal", "lost reply", "trust", "failed then cleanup"} {
		t.Run(scenario, func(t *testing.T) {
			r := &rescueRun{rehearsal: &rehearsal{rebootRun: testJournal(t)}}
			r.result.classification = "infrastructure_error"
			var posts, gets atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
				if q.Method == http.MethodPost {
					posts.Add(1)
					req := checkSubmittedInstance(t, q, "normal")
					if req.RequestID != "request-1" {
						t.Errorf("wrong request ID %q", req.RequestID)
					}
					w.Header().Set("Content-Type", "application/json")
					switch scenario {
					case "internal":
						w.WriteHeader(500)
						io.WriteString(w, `{"error":{"code":"internal","message":"unknown"}}`)
					case "lost reply":
						panic(http.ErrAbortHandler)
					case "accepted", "failed then cleanup":
						w.WriteHeader(201)
						io.WriteString(w, rebootRunning)
					default:
						w.WriteHeader(409)
						io.WriteString(w, `{"error":{"code":"agent_instance_changed","message":"changed"}}`)
					}
					return
				}
				gets.Add(1)
				if scenario == "missing record" {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(404)
					io.WriteString(w, `{"error":{"code":"process_not_found","message":"missing"}}`)
					return
				}
				w.Header().Set("Content-Type", byteStream)
				switch scenario {
				case "changed log":
					io.WriteString(w, "log")
				case "missing log":
				default:
					io.WriteString(w, "log\n")
				}
			}))
			defer srv.Close()
			var err error
			r.url = srv.URL
			r.api, err = r.newClient()
			if err != nil {
				t.Fatal(err)
			}
			req := client.StartRequest{ExpectedInstanceID: "normal", RequestID: "request-1", Argv: []string{"testprog"}}
			err = r.expectRefusal(t.Context(), req, 409, "agent_instance_changed")
			if err == nil && scenario == "missing record" {
				err = r.lookupHelper(t.Context(), rescueJob{id: "process-1"})
			} else if err == nil {
				err = r.readEvidence(t.Context(), "/log", fmt.Sprintf("%x", sha256.Sum256([]byte("log\n"))))
			}
			wantReads := int32(1)
			if scenario == "internal" || scenario == "accepted" || scenario == "lost reply" || scenario == "failed then cleanup" {
				wantReads = 0
			}
			want := "failed"
			switch scenario {
			case "valid":
				want = "passed"
			case "lost reply", "missing record", "internal":
				want = "inconclusive"
			case "trust":
				err = limavm.ErrTrust
				want = "infrastructure_error"
			case "failed then cleanup":
				err = errors.Join(err, limavm.ErrTrust)
			}
			err = r.finishRescue(err)
			events, last, count := readRebootJournal(t, r.file.Name(), "result")
			if last != "result" || count != 1 || events[last]["classification"] != want || (events[last]["error"] == "") != (want == "passed") {
				t.Errorf("got %v, want %s", events[last], want)
			}
			if events[last]["attempts"] != float64(1+wantReads) {
				t.Errorf("attempts %v, want %d", events[last]["attempts"], 1+wantReads)
			}
			if posts.Load() != 1 || (err == nil) != (scenario == "valid") || gets.Load() != wantReads {
				t.Fatalf("posts %d gets %d: %v", posts.Load(), gets.Load(), err)
			}
		})
	}
}
