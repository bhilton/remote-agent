package acceptance

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/bhilton/remote-agent/client"
)

// startBody returns the body of a start request for a command that leaves a
// mark in the file, so that a case can tell whether the command ran.
func startBody(t *testing.T, agent *Agent, marks string) string {
	t.Helper()
	body, err := json.Marshal(client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: steps("mark:" + marks)})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// requireNothingRan fails the case when the agent has a process or the
// command of startBody left its mark.
func requireNothingRan(t *testing.T, agent *Agent, marks string) {
	t.Helper()
	if all, err := agent.Client.Processes(context.Background(), client.ProcessFilter{}); err != nil || len(all) != 0 {
		t.Errorf("the agent lists %d processes (%v), want none", len(all), err)
	}
	if _, err := os.Stat(marks); !os.IsNotExist(err) {
		t.Errorf("the command of a refused request ran (stat error: %v)", err)
	}
}

// A web page open in a browser on the agent's machine can send requests to
// the agent, and developer mode asks for no credentials. The agent refuses
// every request that a browser marks as a page's, and the kind of start
// request a page can send without the browser asking the agent first.
func TestRequestsFromAWebPageAreRefused(t *testing.T) {
	covers(t, "SEC-9", "ADR 0034")
	t.Parallel()
	bothModes(t, requestsFromAWebPageAreRefused)
}

func requestsFromAWebPageAreRefused(t *testing.T, mode agentMode) {
	agent := mode.start(t)
	marks := filepath.Join(t.TempDir(), "marks")
	if !mode.developer() {
		// An authenticated client can reach the agent by names it doesn't know.
		requireReadByName(t, agent)
	}
	made := filepath.Join(t.TempDir(), "made")
	mkdir := "/v1/files/mkdir?path=" + url.QueryEscape(made)
	fromPage := func(contentType string) func(*http.Request) {
		return func(request *http.Request) {
			request.Header.Set("Origin", "http://other.example")
			if contentType != "" {
				request.Header.Set("Content-Type", contentType)
			}
		}
	}
	asText := func(request *http.Request) { request.Header.Set("Content-Type", "text/plain") }
	cases := map[string]struct {
		method, path, body string
		prepare            func(*http.Request)
		status             int
		code               string
	}{
		// What a form on a page can send to any address.
		"start sent as text, from a page": {
			http.MethodPost, "/v1/processes", startBody(t, agent, marks), fromPage("text/plain"),
			http.StatusForbidden, "origin_not_allowed",
		},
		"start sent as JSON, from a page": {
			http.MethodPost, "/v1/processes", startBody(t, agent, marks), fromPage("application/json"),
			http.StatusForbidden, "origin_not_allowed",
		},
		"a request without a body, from a page": {
			http.MethodPost, mkdir, "", fromPage(""),
			http.StatusForbidden, "origin_not_allowed",
		},
		"a read, from a page": {
			http.MethodGet, "/v1/agent", "", fromPage(""),
			http.StatusForbidden, "origin_not_allowed",
		},
		// The same start request with nothing that names a page.
		"start sent as text": {
			http.MethodPost, "/v1/processes", startBody(t, agent, marks), asText,
			http.StatusUnsupportedMediaType, "unsupported_media_type",
		},
		"start sent as nothing": {
			http.MethodPost, "/v1/processes", startBody(t, agent, marks), func(*http.Request) {},
			http.StatusUnsupportedMediaType, "unsupported_media_type",
		},
		"exclusive mkdir from a page": {
			http.MethodPost, mkdir, `{"exclusive":true}`, fromPage("application/json"),
			http.StatusForbidden, "origin_not_allowed",
		},
		"exclusive mkdir sent as text": {
			http.MethodPost, mkdir, `{"exclusive":true}`, asText,
			http.StatusUnsupportedMediaType, "unsupported_media_type",
		},
		"a body without parameters sent as text": {
			http.MethodPost, mkdir, "{}", asText,
			http.StatusUnsupportedMediaType, "unsupported_media_type",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			status, code := sendRawWith(t, agent, tc.method, tc.path, tc.body, tc.prepare)
			if status != tc.status || code != tc.code {
				t.Errorf("got status %d with code %q, want %d with %q", status, code, tc.status, tc.code)
			}
		})
	}
	requireNothingRan(t, agent, marks)
	if _, err := os.Stat(made); !os.IsNotExist(err) {
		t.Errorf("a refused request made the directory (stat error: %v)", err)
	}
}

// A page can point its own host name at the loopback address once the
// browser has loaded it. The browser then sends the page's requests as
// requests to the page's own site, with that name as Host and nothing that
// marks them as a page's. An agent that serves without authentication on a
// loopback address answers only to a name of the machine it runs on.
func TestLoopbackAgentAnswersOnlyToALoopbackHost(t *testing.T) {
	covers(t, "SEC-9", "SEC-3", "ADR 0034")
	t.Parallel()
	agent := startAgent(t)
	marks := filepath.Join(t.TempDir(), "marks")
	addressedTo := func(host string) func(*http.Request) {
		return func(request *http.Request) {
			request.Host = host
			if request.ContentLength != 0 {
				request.Header.Set("Content-Type", "application/json")
			}
		}
	}
	for _, host := range []string{"other.example", "other.example:8443", "localhost.other.example", "192.0.2.7:8443"} {
		if status, code := sendRawWith(t, agent, http.MethodGet, "/v1/agent", "", addressedTo(host)); status != http.StatusForbidden || code != "host_not_allowed" {
			t.Errorf("a read addressed to %s: status %d with code %q, want 403 host_not_allowed", host, status, code)
		}
		if status, code := sendRawWith(t, agent, http.MethodPost, "/v1/processes", startBody(t, agent, marks), addressedTo(host)); status != http.StatusForbidden || code != "host_not_allowed" {
			t.Errorf("a start addressed to %s: status %d with code %q, want 403 host_not_allowed", host, status, code)
		}
	}
	requireNothingRan(t, agent, marks)
	// The port is not part of the rule: a forwarded port has another number.
	for _, host := range []string{"localhost", "localhost:9000", "127.0.0.1:9000", "[::1]:9000"} {
		if status, code := sendRawWith(t, agent, http.MethodGet, "/v1/agent", "", addressedTo(host)); status != http.StatusOK {
			t.Errorf("a read addressed to %s: status %d with code %q, want 200", host, status, code)
		}
	}
}

// An agent that other machines reach is addressed by names it does not
// know, so it cannot hold the Host header against anything. It still
// refuses a request that a browser marks as a page's.
func TestAgentOnEveryInterfaceAnswersToAnyHost(t *testing.T) {
	covers(t, "SEC-9", "ADR 0034")
	if testing.Short() {
		// An agent that listens on every interface makes the firewall of
		// a desktop operating system ask the person at the keyboard.
		t.Skip("listens on every interface; skipped with -short")
	}
	t.Parallel()
	agent := startAgent(t,
		withSetting("listen", "0.0.0.0:0"),
		withSetting("developer", map[string]any{"allow_non_loopback": true}),
	)
	requireReadByName(t, agent)
	fromPage := func(request *http.Request) { request.Header.Set("Origin", "http://other.example") }
	if status, code := sendRawWith(t, agent, http.MethodGet, "/v1/agent", "", fromPage); status != http.StatusForbidden || code != "origin_not_allowed" {
		t.Errorf("a read from a page: status %d with code %q, want 403 origin_not_allowed", status, code)
	}
}

func requireReadByName(t *testing.T, agent *Agent) {
	t.Helper()
	named := func(request *http.Request) { request.Host = "other.example:8443" }
	if status, code := sendRawWith(t, agent, http.MethodGet, "/v1/agent", "", named); status != http.StatusOK {
		t.Errorf("a read addressed by name: status %d with code %q, want 200", status, code)
	}
}
