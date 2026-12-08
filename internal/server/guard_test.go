package server

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// doRequest sends a request with the given headers. A header named Host
// sets the host the request is addressed to.
func (a *testAPI) doRequest(method, target, body string, headers map[string]string) *httptest.ResponseRecorder {
	a.t.Helper()
	request := httptest.NewRequest(method, target, strings.NewReader(body))
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	recorder := httptest.NewRecorder()
	a.handler.ServeHTTP(recorder, request)
	return recorder
}

// A browser puts an Origin header on every request a page makes that can
// change something. The agent serves no page, so such a request is refused
// whatever else it says, and has no effect.
func TestRequestsFromAWebPageAreRefused(t *testing.T) {
	api := newTestAPI(t)
	made := filepath.Join(t.TempDir(), "made")
	json := "application/json"
	cases := map[string]struct {
		method, target, body string
		headers              map[string]string
	}{
		// The request of defect F12: a page can send it to another origin
		// without asking first, because text/plain is a type a form may use.
		"start as a form would send it": {
			http.MethodPost, "/v1/processes", `{"argv":["prog"]}`,
			map[string]string{"Origin": "http://other.example", "Content-Type": "text/plain"},
		},
		"start as a client would send it": {
			http.MethodPost, "/v1/processes", `{"argv":["prog"]}`,
			map[string]string{"Origin": "http://other.example", "Content-Type": json},
		},
		// A request without a body has no Content-Type to check, so only
		// the Origin header gives it away.
		"mkdir without a body": {
			http.MethodPost, target("/v1/files/mkdir", made), "",
			map[string]string{"Origin": "http://other.example"},
		},
		"the agent's own address as origin": {
			http.MethodPost, target("/v1/files/mkdir", made), "",
			map[string]string{"Origin": "http://127.0.0.1:8443"},
		},
		"an opaque origin": {
			http.MethodPost, target("/v1/files/mkdir", made), "",
			map[string]string{"Origin": "null"},
		},
		"a read":          {http.MethodGet, "/v1/agent", "", map[string]string{"Origin": "http://other.example"}},
		"a preflight":     {http.MethodOptions, "/v1/processes", "", map[string]string{"Origin": "http://other.example"}},
		"an unknown path": {http.MethodGet, "/v1/nothing", "", map[string]string{"Origin": "http://other.example"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			response := api.doRequest(tc.method, tc.target, tc.body, tc.headers)
			requireError(t, name, response, http.StatusForbidden, codeOriginNotAllowed)
			if got := response.Header().Get("Access-Control-Allow-Origin"); got != "" {
				t.Errorf("Access-Control-Allow-Origin = %q, want none: it would let the page read the answer", got)
			}
		})
	}
	if list := api.do(http.MethodGet, "/v1/processes", ""); !strings.Contains(list.Body.String(), `"processes":[]`) {
		t.Errorf("a refused request started a process: %s", list.Body)
	}
	if _, err := os.Stat(made); !os.IsNotExist(err) {
		t.Errorf("a refused request made the directory (stat error: %v)", err)
	}
	if !strings.Contains(api.log.String(), "http://other.example") {
		t.Errorf("the refusal is not in the agent's log: %s", api.log)
	}
}

// With the address of a page rebound to the loopback address, a browser
// sends the page's requests to the agent as requests to the page's own
// site: no Origin header, and the name of the page's site as Host. An agent
// that only the same machine can reach therefore answers only to a name of
// that machine.
func TestLoopbackHostOnly(t *testing.T) {
	answered := false
	inner := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		answered = true
		w.WriteHeader(http.StatusNoContent)
	})
	log := &strings.Builder{}
	handler := LoopbackHostOnly(inner, slog.New(slog.NewJSONHandler(log, nil)))
	cases := map[string]bool{
		"127.0.0.1:8443":          true,
		"127.0.0.1":               true,
		"127.0.0.2:9000":          true,
		"localhost:8443":          true,
		"localhost":               true,
		"LocalHost:8443":          true,
		"[::1]:8443":              true,
		"[::1]":                   true,
		"[::ffff:127.0.0.1]:8443": true,

		"":                             false,
		"other.example":                false,
		"other.example:8443":           false,
		"localhost.other.example:8443": false,
		"127.0.0.1.other.example:8443": false,
		"192.0.2.7:8443":               false,
		"[2001:db8::1]:8443":           false,
		"0.0.0.0:8443":                 false,
		"localhost@other.example:8443": false,
		"localhost.":                   false,
		"notlocalhost":                 false,
	}
	for host, want := range cases {
		t.Run(host, func(t *testing.T) {
			answered = false
			request := httptest.NewRequest(http.MethodGet, "/v1/agent", nil)
			request.Host = host
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, request)
			if answered != want {
				t.Fatalf("answered = %v, want %v (status %d)", answered, want, recorder.Code)
			}
			if !want {
				requireError(t, host, recorder, http.StatusForbidden, codeHostNotAllowed)
			}
		})
	}
	if !strings.Contains(log.String(), "other.example") {
		t.Errorf("the refusal is not in the log: %s", log)
	}
}

// A JSON body must be declared as JSON. A page can send text/plain and the
// form types to another origin without asking first, and cannot send
// application/json that way.
func TestJSONBodiesNeedTheirContentType(t *testing.T) {
	api := newTestAPI(t)
	start := func(contentType string) *httptest.ResponseRecorder {
		headers := map[string]string{}
		if contentType != "" {
			headers["Content-Type"] = contentType
		}
		return api.doRequest(http.MethodPost, "/v1/processes", `{"argv":["prog"]}`, headers)
	}
	for _, contentType := range []string{"", "text/plain", "application/x-www-form-urlencoded", "multipart/form-data; boundary=x", "application/jsonx", "text/json"} {
		requireError(t, "start as "+contentType, start(contentType), http.StatusUnsupportedMediaType, codeUnsupportedMediaType)
	}
	if list := api.do(http.MethodGet, "/v1/processes", ""); !strings.Contains(list.Body.String(), `"processes":[]`) {
		t.Errorf("a refused request started a process: %s", list.Body)
	}
	for _, contentType := range []string{"application/json", "application/json; charset=utf-8", "Application/JSON"} {
		if response := start(contentType); response.Code != http.StatusCreated {
			t.Errorf("start as %q: status %d, body %s, want 201", contentType, response.Code, response.Body)
		}
	}

	// A request that takes no parameters may come without a body, and then
	// without a Content-Type. A body it does send follows the same rule.
	made := filepath.Join(t.TempDir(), "made")
	mkdir := target("/v1/files/mkdir", made)
	plain := map[string]string{"Content-Type": "text/plain"}
	requireError(t, "mkdir with a body as text", api.doRequest(http.MethodPost, mkdir, "{}", plain), http.StatusUnsupportedMediaType, codeUnsupportedMediaType)
	requireError(t, "mkdir with a body of no type", api.doRequest(http.MethodPost, mkdir, "{}", nil), http.StatusUnsupportedMediaType, codeUnsupportedMediaType)
	if _, err := os.Stat(made); !os.IsNotExist(err) {
		t.Errorf("a refused request made the directory (stat error: %v)", err)
	}
	if response := api.doRequest(http.MethodPost, mkdir, "", plain); response.Code != http.StatusCreated {
		t.Errorf("mkdir without a body: status %d, body %s, want 201", response.Code, response.Body)
	}
	if response := api.doRequest(http.MethodPost, mkdir, "{}", map[string]string{"Content-Type": "application/json"}); response.Code != http.StatusOK {
		t.Errorf("mkdir with a JSON body: status %d, body %s, want 200", response.Code, response.Body)
	}

	// The content of a file is not JSON, and an upload says what it likes.
	file := filepath.Join(t.TempDir(), "upload.txt")
	if response := api.doRequest(http.MethodPut, target("/v1/files/content", file), "content", plain); response.Code != http.StatusCreated {
		t.Errorf("upload as text/plain: status %d, body %s, want 201", response.Code, response.Body)
	}
}
