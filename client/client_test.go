package client

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// serverReplying starts a test server that answers every request with the
// given status and body. It returns a Client for it and a channel that
// receives the method and path of each request.
func serverReplying(t *testing.T, status int, body string) (*Client, <-chan string) {
	t.Helper()
	seen := make(chan string, 10)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Method + " " + r.URL.Path
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	// A base URL with a trailing slash must work as well as one without.
	c, err := New(server.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	return c, seen
}

func TestAgent(t *testing.T) {
	c, seen := serverReplying(t, http.StatusOK,
		`{"version":"1.2.3","os":"linux","arch":"arm64","started_at":"2026-12-07T10:15:00.5Z","developer_mode":true,
			"boot_id":"linux:abc","boot_mode":"safe","added_later":1}`)
	info, err := c.Agent(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := AgentInfo{
		Version:       "1.2.3",
		OS:            "linux",
		Arch:          "arm64",
		StartedAt:     time.Date(2026, 12, 7, 10, 15, 0, 500000000, time.UTC),
		DeveloperMode: true,
		BootID:        "linux:abc",
		BootMode:      BootModeSafe,
	}
	if *info != want {
		t.Errorf("got %+v, want %+v", *info, want)
	}
	if request := <-seen; request != "GET /v1/agent" {
		t.Errorf("request was %s, want GET /v1/agent", request)
	}
}

func TestErrorResponses(t *testing.T) {
	cases := map[string]struct {
		status int
		body   string
		want   Error
	}{
		"agent error format": {
			http.StatusNotFound, `{"error":{"code":"not_found","message":"no such endpoint"}}`,
			Error{StatusCode: 404, Code: "not_found", Message: "no such endpoint"},
		},
		"plain text from a proxy": {
			http.StatusBadGateway, "upstream unavailable\n",
			Error{StatusCode: 502, Message: "upstream unavailable"},
		},
		"empty body": {
			http.StatusServiceUnavailable, "",
			Error{StatusCode: 503, Message: "Service Unavailable"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			c, _ := serverReplying(t, tc.status, tc.body)
			_, err := c.Agent(context.Background())
			var got *Error
			if !errors.As(err, &got) {
				t.Fatalf("error = %v, want an *Error", err)
			}
			if *got != tc.want {
				t.Errorf("got %+v, want %+v", *got, tc.want)
			}
		})
	}
}

func TestAgentRejectsMalformedSuccess(t *testing.T) {
	c, _ := serverReplying(t, http.StatusOK, `not json`)
	if _, err := c.Agent(context.Background()); err == nil {
		t.Error("no error for a body that is not JSON")
	}
}

func TestNewRejectsUnusableBaseURLs(t *testing.T) {
	for _, base := range []string{"", "127.0.0.1:8443", "ftp://host", "http://", "http://bad host"} {
		if _, err := New(base); err == nil {
			t.Errorf("New(%q) returned no error", base)
		}
	}
}

func TestWithHTTPClient(t *testing.T) {
	c, _ := serverReplying(t, http.StatusOK, `{}`)
	calls := 0
	hc := &http.Client{Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		return http.DefaultTransport.RoundTrip(r)
	})}
	WithHTTPClient(hc)(c)
	if _, err := c.Agent(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Errorf("the custom HTTP client saw %d requests, want 1", calls)
	}
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
