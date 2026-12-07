package acceptance

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"runtime"
	"testing"
	"time"
)

// GET /v1/agent in developer mode: the agent serves with no credentials set
// up, and describes itself.
func TestAgentDescribesItself(t *testing.T) {
	covers(t, "SEC-2", "OPS-7", "PLAT-1", "ADR 0012")
	t.Parallel()
	before := time.Now().Add(-time.Second)
	agent := startAgent(t)

	info, err := agent.Client.Agent(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if info.Version == "" {
		t.Error("version is empty")
	}
	// The suite builds the agent for the machine it runs on.
	if info.OS != runtime.GOOS || info.Arch != runtime.GOARCH {
		t.Errorf("os/arch = %s/%s, want %s/%s", info.OS, info.Arch, runtime.GOOS, runtime.GOARCH)
	}
	if !info.DeveloperMode {
		t.Error("developer_mode is false for an agent started with --dev")
	}
	if info.StartedAt.Before(before) || info.StartedAt.After(time.Now().Add(time.Second)) {
		t.Errorf("started_at = %s, want a time during this case", info.StartedAt)
	}
	if info.StartedAt.Location() != time.UTC {
		t.Errorf("started_at = %s, want it in UTC", info.StartedAt)
	}

	again, err := agent.Client.Agent(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !again.StartedAt.Equal(info.StartedAt) {
		t.Errorf("started_at changed between two requests: %s, then %s", info.StartedAt, again.StartedAt)
	}
}

// Every error has the HTTP status plus {"error": {"code", "message"}}.
func TestErrorsUseTheDocumentedFormat(t *testing.T) {
	covers(t, "ADR 0012")
	t.Parallel()
	agent := startAgent(t)
	cases := map[string]struct {
		method, path string
		status       int
		code         string
	}{
		"unknown path": {http.MethodGet, "/v1/no-such-endpoint", http.StatusNotFound, "not_found"},
		"outside v1":   {http.MethodGet, "/", http.StatusNotFound, "not_found"},
		"wrong method": {http.MethodDelete, "/v1/agent", http.StatusMethodNotAllowed, "method_not_allowed"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			request, err := http.NewRequest(tc.method, agent.BaseURL+tc.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			response, err := agent.HTTP.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			body, err := io.ReadAll(response.Body)
			if err != nil {
				t.Fatal(err)
			}
			var parsed struct {
				Error struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			if err := json.Unmarshal(body, &parsed); err != nil {
				t.Fatalf("body %q is not JSON: %v", body, err)
			}
			if response.StatusCode != tc.status || parsed.Error.Code != tc.code {
				t.Errorf("got status %d with code %q, want %d with %q", response.StatusCode, parsed.Error.Code, tc.status, tc.code)
			}
			if parsed.Error.Message == "" {
				t.Error("error.message is empty")
			}
			if got := response.Header.Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", got)
			}
		})
	}
}
