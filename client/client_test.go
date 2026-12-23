package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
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

func TestAgentRequiresPositiveCleanupEvidence(t *testing.T) {
	for _, body := range []string{`{}`, `{"process_cleanup_ready":false}`} {
		c, _ := serverReplying(t, http.StatusOK, body)
		info, err := c.Agent(t.Context())
		if err != nil || info.ProcessCleanupReady {
			t.Fatalf("%s: %+v, %v", body, info, err)
		}
	}
}

// TestAgentWithoutInstanceID checks that older agents supply no usable identity.
func TestAgentWithoutInstanceID(t *testing.T) {
	c, _ := serverReplying(t, http.StatusOK, `{"boot_id":"boot-a","started_at":"2026-12-07T10:15:00Z"}`)
	info, err := c.Agent(t.Context())
	if err != nil || info.InstanceID != "" {
		t.Fatalf("legacy agent: %+v, %v", info, err)
	}
}

func TestAgent(t *testing.T) {
	c, seen := serverReplying(t, http.StatusOK,
		`{"version":"1.2.3","os":"linux","arch":"arm64","instance_id":"instance-a","started_at":"2026-12-07T10:15:00.5Z","developer_mode":true,
			"request_index_complete":true,"process_containment":"process_group","process_containment_available":true,"process_cleanup_ready":true,
			"boot_id":"linux:abc","boot_mode":"safe","added_later":1}`)
	info, err := c.Agent(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := AgentInfo{
		Version:                     "1.2.3",
		OS:                          "linux",
		Arch:                        "arm64",
		InstanceID:                  "instance-a",
		StartedAt:                   time.Date(2026, 12, 7, 10, 15, 0, 500000000, time.UTC),
		DeveloperMode:               true,
		RequestIndexComplete:        true,
		ProcessContainment:          ContainmentProcessGroup,
		ProcessContainmentAvailable: true,
		ProcessCleanupReady:         true,
		BootID:                      "linux:abc",
		BootMode:                    BootModeSafe,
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

func TestJSONResponseLimit(t *testing.T) {
	// The prefix alone is valid JSON. Stopping exactly at the limit
	// would silently accept the oversized response.
	for _, body := range []string{"{}", "{} "} {
		data, err := readJSONBody(strings.NewReader(body), 2)
		if len(body) == 2 {
			if err != nil || string(data) != body {
				t.Errorf("exact fit: %q, %v", data, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), "exceeds") {
			t.Errorf("overflow: %q, %v", data, err)
		}
	}
}

func TestLargeErrorKeepsStatus(t *testing.T) {
	c, _ := serverReplying(t, http.StatusBadGateway, strings.Repeat("x", (16<<20)+1))
	_, processErr := c.Process(t.Context(), "id", ProcessOptions{})
	_, streamErr := c.stream(t.Context(), "/stream", nil, nil, "")
	for _, err := range []error{processErr, streamErr} {
		var response *Error
		if !errors.As(err, &response) || response.StatusCode != http.StatusBadGateway || response.Code != "" || !strings.Contains(response.Message, "exceeds") || len(response.Message) > 200 {
			t.Error("expected 502 with a size diagnostic instead of a truncated body")
		}
	}
}

func TestReadErrorKeepsCause(t *testing.T) {
	resp := &http.Response{StatusCode: http.StatusBadGateway, Body: io.NopCloser(iotest.ErrReader(context.Canceled))}
	_, err := decodeJSON(resp, http.MethodGet, "/v1/processes", &ProcessPage{})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("read failure lost its cause: %v", err)
	}
}
