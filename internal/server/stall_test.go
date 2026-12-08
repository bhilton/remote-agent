package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// testStall is the stall limit of the tests on a socket. What must not trip
// it is kept at a third of it or less, and what must trip it is given many
// times it, so that a loaded machine does not make a test fail.
const testStall = 300 * time.Millisecond

// stallLimits are limits with testStall and an idle limit that no test
// reaches.
var stallLimits = Limits{IdleTimeout: time.Minute, StallTimeout: testStall}

// requireStallLogged fails the test unless the server's log has exactly one
// line about a stall, at level info, that names the request and part.
func requireStallLogged(t *testing.T, server *liveServer, method, path, part string) {
	t.Helper()
	// The line is written when the handler has returned, which can be a
	// moment after the client sees the end of the response.
	var lines []string
	for start := time.Now(); time.Since(start) < answerWait; time.Sleep(10 * time.Millisecond) {
		if lines = logLines(server.log, "stood still"); len(lines) > 0 {
			break
		}
	}
	if len(lines) != 1 {
		t.Fatalf("the log has %d lines about a stall, want 1: %q", len(lines), server.log)
	}
	var line map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &line); err != nil {
		t.Fatal(err)
	}
	if line["level"] != "INFO" || line["method"] != method || line["path"] != path || line["stalled"] != part {
		t.Errorf("the log line is %q, want level INFO, method %s, path %s and stalled %q", lines[0], method, path, part)
	}
}

// A request body that stops arriving is answered with 408 and the code
// request_timeout, and the connection is closed: the rest of the body could
// arrive at any time and not be told from a new request.
func TestStalledRequestBodyIsAnsweredAndTheConnectionClosed(t *testing.T) {
	cases := map[string]struct {
		method, path, contentType string
	}{
		"upload": {http.MethodPut, "/v1/files/content", "application/octet-stream"},
		"start":  {http.MethodPost, "/v1/processes", "application/json"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			server := startLive(t, newTestAPI(t).handler, stallLimits)
			c := server.dial()
			target := tc.path
			if tc.method == http.MethodPut {
				target += "?path=" + url.QueryEscape(filepath.Join(dir, "upload.bin"))
			}
			c.send("%s %s HTTP/1.1\r\nHost: test\r\nContent-Type: %s\r\nContent-Length: 100\r\n\r\n{\"",
				tc.method, target, tc.contentType)

			response, body := c.body(tc.method)
			var answer errorBody
			_ = json.Unmarshal([]byte(body), &answer)
			if response.StatusCode != http.StatusRequestTimeout || answer.Error.Code != codeRequestTimeout {
				t.Errorf("status %d with %q, want 408 with the code %s", response.StatusCode, body, codeRequestTimeout)
			}
			if !response.Close {
				t.Errorf("the response has no Connection: close")
			}
			c.requireClosed("the rest of the body could not be told from a new request")
			requireStallLogged(t, server, tc.method, tc.path, "request body")
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
				t.Errorf("the directory holds %d entries (%v), want none", len(entries), err)
			}
		})
	}
}

// stallingBody delivers its text and then reports what the stall guard
// reports for a body that stopped arriving.
type stallingBody struct {
	sent io.Reader
}

func (b *stallingBody) Read(buffer []byte) (int, error) {
	n, err := b.sent.Read(buffer)
	if errors.Is(err, io.EOF) {
		err = &stallError{waited: time.Minute}
	}
	return n, err
}

// Every handler that reads a body answers one that stopped arriving with
// 408, wherever in the body it stopped, and none takes it for a body that
// is wrong.
func TestEveryHandlerThatReadsABodyAnswersAStallWith408(t *testing.T) {
	api := newTestAPI(t)
	dir := t.TempDir()
	cases := map[string]struct {
		method, target, sent string
	}{
		"upload":                       {http.MethodPut, target("/v1/files/content", filepath.Join(dir, "upload.bin")), "abc"},
		"start, inside the object":     {http.MethodPost, "/v1/processes", `{"argv":`},
		"start, after the object":      {http.MethodPost, "/v1/processes", `{"argv":["x"]}`},
		"no parameters, before a byte": {http.MethodPost, target("/v1/files/mkdir", filepath.Join(dir, "a")), ""},
		"no parameters, after {}":      {http.MethodPost, target("/v1/files/mkdir", filepath.Join(dir, "b")), "{}"},
	}
	for name, tc := range cases {
		request := httptest.NewRequest(tc.method, tc.target, &stallingBody{sent: strings.NewReader(tc.sent)})
		request.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		api.handler.ServeHTTP(recorder, request)
		message := requireError(t, name, recorder, http.StatusRequestTimeout, codeRequestTimeout)
		if !strings.Contains(message, "60 seconds") {
			t.Errorf("%s: the message %q does not say how long the agent waited", name, message)
		}
		if got := recorder.Header().Get("Connection"); got != "close" {
			t.Errorf("%s: Connection = %q, want close", name, got)
		}
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Errorf("the directory holds %d entries (%v), want none", len(entries), err)
	}
	if api.log.Len() != 0 {
		t.Errorf("the agent's log holds %q, want nothing", api.log)
	}
}

// The limit is on standing still, not on how long a body takes: one that
// arrives in pieces, each in time, is read whole.
func TestSlowBodyThatKeepsArrivingIsAccepted(t *testing.T) {
	t.Parallel()
	server := startLive(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		content, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		_, _ = w.Write(content)
	}), stallLimits)
	const piece, pieces = "0123456789", 10
	c := server.dial()
	c.send("PUT / HTTP/1.1\r\nHost: test\r\nContent-Length: %d\r\n\r\n", len(piece)*pieces)
	// A third of the limit between pieces, more than three limits in all.
	for range pieces {
		time.Sleep(testStall / 3)
		c.send("%s", piece)
	}
	if response, body := c.body(http.MethodPut); response.StatusCode != http.StatusOK || body != strings.Repeat(piece, pieces) {
		t.Errorf("status %d with %q, want 200 with the whole body", response.StatusCode, body)
	}
}

// A handler that answers without reading the body that the client announced
// still gets its answer out, and the connection is closed, when the client
// sends no byte of the body. Before it sends the response, the server reads
// what is left of the body to be able to reuse the connection, and that
// read must not wait for ever.
func TestUnreadBodyThatNeverArrivesDoesNotHoldTheResponse(t *testing.T) {
	t.Parallel()
	server := startLive(t, http.HandlerFunc(answerOK), stallLimits)
	c := server.dial()
	c.send("POST / HTTP/1.1\r\nHost: test\r\nContent-Length: 100\r\n\r\n")
	if response, body := c.body(http.MethodPost); response.StatusCode != http.StatusOK || body != "ok" {
		t.Errorf("status %d with %q, want 200 with ok", response.StatusCode, body)
	}
	c.requireClosed("the body it announced never arrived")
	requireStallLogged(t, server, http.MethodPost, "/", "request body")
}

// A response that the client stops taking is ended: the handler's write
// fails, and the server's log says why.
func TestStalledResponseIsEnded(t *testing.T) {
	t.Parallel()
	failed := make(chan error, 1)
	server := startLive(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// Far more than the operating system holds for a connection.
		piece := make([]byte, 64<<10)
		for range (1 << 30) / len(piece) {
			if _, err := w.Write(piece); err != nil {
				failed <- err
				return
			}
		}
		failed <- nil
	}), stallLimits)
	c := server.dial()
	c.send("GET /download HTTP/1.1\r\nHost: test\r\n\r\n")

	select {
	case err := <-failed:
		if err == nil {
			t.Fatal("the handler wrote a gigabyte to a client that read nothing")
		}
	case <-time.After(answerWait):
		t.Fatalf("the handler was still writing to a client that read nothing after %s", answerWait)
	}
	requireStallLogged(t, server, http.MethodGet, "/download", "response")
}

// quietHandler is a request that waits: it reads its body, if asked to,
// stays quiet for three stall limits and then answers. With stream set it
// sends a part of its answer before the wait. It reports on cancelled
// whether its request's context was cancelled while it waited.
func quietHandler(readBody, stream bool, cancelled chan<- bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		controller := http.NewResponseController(w)
		if readBody {
			// As decodeStart does it: the object, then a look for more.
			decoder := json.NewDecoder(r.Body)
			var body map[string]any
			if err := decoder.Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
				http.Error(w, "more than one object", http.StatusBadRequest)
				return
			}
		}
		if stream {
			// Twice, because the first flush is when the server reads what
			// is left of an unread body.
			for _, part := range []string{"first\n", "second\n"} {
				_, _ = io.WriteString(w, part)
				_ = controller.Flush()
			}
		}
		select {
		case <-r.Context().Done():
			cancelled <- true
		case <-time.After(3 * testStall):
			cancelled <- false
		}
		_, _ = io.WriteString(w, "last\n")
	})
}

// A request that waits is not a transfer that stalls: neither a wait after
// a body that was read, nor one without a body, nor a response that is
// quiet between two parts is ended. The server reads the connection in the
// background while such a request waits, and the guard must leave no read
// deadline on it that would end that read.
func TestQuietRequestsAreNotEnded(t *testing.T) {
	cases := map[string]struct {
		readBody, stream bool
		request          string
		want             string
	}{
		"wait after a body": {
			readBody: true,
			request:  "POST / HTTP/1.1\r\nHost: test\r\nContent-Length: 2\r\n\r\n{}",
			want:     "last\n",
		},
		"wait without a body": {
			request: "GET / HTTP/1.1\r\nHost: test\r\n\r\n",
			want:    "last\n",
		},
		"quiet stream without a body": {
			stream:  true,
			request: "GET / HTTP/1.1\r\nHost: test\r\n\r\n",
			want:    "first\nsecond\nlast\n",
		},
		"quiet stream with a body it does not read": {
			stream:  true,
			request: "GET / HTTP/1.1\r\nHost: test\r\nContent-Length: 2\r\n\r\n{}",
			want:    "first\nsecond\nlast\n",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cancelled := make(chan bool, 1)
			server := startLive(t, quietHandler(tc.readBody, tc.stream, cancelled), stallLimits)
			c := server.dial()
			c.send("%s", tc.request)
			method, _, _ := strings.Cut(tc.request, " ")
			response, body := c.body(method)
			if <-cancelled {
				t.Error("the request's context was cancelled while it waited")
			}
			if response.StatusCode != http.StatusOK || body != tc.want {
				t.Errorf("status %d with %q, want 200 with %q", response.StatusCode, body, tc.want)
			}
		})
	}
}

// A connection that was idle for longer than the stall limit between two
// requests still carries an upload that waits for "100 Continue". The
// server writes that line itself, when the handler first reads the body,
// before the guard has written anything for the request.
func TestExpectContinueAfterAPauseLongerThanTheStallLimit(t *testing.T) {
	t.Parallel()
	server := startLive(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		content, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		_, _ = w.Write(content)
	}), Limits{IdleTimeout: time.Minute, StallTimeout: 200 * time.Millisecond})
	c := server.dial()
	c.send("GET / HTTP/1.1\r\nHost: test\r\n\r\n")
	if response, _ := c.body(http.MethodGet); response.StatusCode != http.StatusOK {
		t.Fatalf("the first request was answered with status %d", response.StatusCode)
	}
	time.Sleep(700 * time.Millisecond)

	c.send("PUT / HTTP/1.1\r\nHost: test\r\nExpect: 100-continue\r\nContent-Length: 5\r\n\r\n")
	if response := c.response(http.MethodPut); response.StatusCode != http.StatusContinue {
		t.Fatalf("the upload was answered with status %d, want 100 first", response.StatusCode)
	}
	c.send("hello")
	if response, body := c.body(http.MethodPut); response.StatusCode != http.StatusOK || body != "hello" {
		t.Errorf("status %d with %q, want 200 with hello", response.StatusCode, body)
	}
}
