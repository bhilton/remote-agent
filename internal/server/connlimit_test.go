package server

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

// The tests of LimitConnections use real sockets on the loopback address,
// because what the limit is about is when the listener accepts a
// connection that the operating system already holds.

// notYet is how long a test watches for something that must not happen. A
// mistake shows within it on any machine; a pass is not proof, but the
// tests that show the opposite use answerWait.
const notYet = 300 * time.Millisecond

// acceptResult is what one call of Accept returned.
type acceptResult struct {
	conn net.Conn
	err  error
}

// newLimited returns a limited listener on the loopback address and the
// log that it writes to.
func newLimited(t *testing.T, max int) (*limitedListener, *lockedBuffer) {
	t.Helper()
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	log := &lockedBuffer{}
	listener := LimitConnections(inner, max, slog.New(slog.NewJSONHandler(log, nil))).(*limitedListener)
	t.Cleanup(func() { _ = listener.Close() })
	return listener, log
}

// connect opens a client connection to listener. The operating system
// completes it whether or not the listener accepts it.
func connect(t *testing.T, listener net.Listener) net.Conn {
	t.Helper()
	conn, err := net.DialTimeout("tcp", listener.Addr().String(), answerWait)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// acceptAsync calls Accept in a goroutine of its own and reports what it
// returned.
func acceptAsync(t *testing.T, listener net.Listener) <-chan acceptResult {
	result := make(chan acceptResult, 1)
	go func() {
		conn, err := listener.Accept()
		if conn != nil {
			t.Cleanup(func() { _ = conn.Close() })
		}
		result <- acceptResult{conn, err}
	}()
	return result
}

// requireAccepted waits for an Accept to return a connection.
func requireAccepted(t *testing.T, result <-chan acceptResult) net.Conn {
	t.Helper()
	select {
	case r := <-result:
		if r.err != nil {
			t.Fatalf("Accept failed: %v", r.err)
		}
		return r.conn
	case <-time.After(answerWait):
		t.Fatalf("Accept did not return within %s", answerWait)
		return nil
	}
}

// requireWaiting fails the test if an Accept returns within notYet.
func requireWaiting(t *testing.T, result <-chan acceptResult, why string) {
	t.Helper()
	select {
	case r := <-result:
		t.Fatalf("Accept returned (%v, %v), want it to wait: %s", r.conn, r.err, why)
	case <-time.After(notYet):
	}
}

// accept accepts one connection whose client has connected already.
func accept(t *testing.T, listener net.Listener) net.Conn {
	t.Helper()
	return requireAccepted(t, acceptAsync(t, listener))
}

// At the limit, Accept waits, although a client has connected, and accepts
// it once an accepted connection is closed.
func TestAcceptWaitsAtTheLimitUntilAConnectionIsClosed(t *testing.T) {
	t.Parallel()
	listener, _ := newLimited(t, 2)
	for range 3 {
		connect(t, listener)
	}
	first := accept(t, listener)
	accept(t, listener)
	third := acceptAsync(t, listener)
	requireWaiting(t, third, "two connections are open, which is the limit")

	_ = first.Close()
	requireAccepted(t, third)
}

// A connection that is closed twice gives back one place.
func TestClosingAConnectionTwiceGivesBackOnePlace(t *testing.T) {
	t.Parallel()
	listener, _ := newLimited(t, 2)
	for range 4 {
		connect(t, listener)
	}
	first := accept(t, listener)
	accept(t, listener)
	_ = first.Close()
	_ = first.Close()

	accept(t, listener)
	requireWaiting(t, acceptAsync(t, listener), "the second close of one connection gave back a second place")
}

// An accepted connection can still end its sending side alone. The HTTP
// server does that before it closes a connection whose request body it did
// not read, so that the client gets the whole response before the close.
func TestAcceptedConnectionCanEndItsSendingSide(t *testing.T) {
	t.Parallel()
	listener, _ := newLimited(t, 1)
	client := connect(t, listener)
	accepted := accept(t, listener)

	half, ok := accepted.(interface{ CloseWrite() error })
	if !ok {
		t.Fatal("the accepted connection has no CloseWrite, so the HTTP server cannot end a response before it closes")
	}
	if err := half.CloseWrite(); err != nil {
		t.Fatalf("CloseWrite: %v", err)
	}
	_ = client.SetDeadline(time.Now().Add(answerWait))
	if _, err := client.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("the client read %v after the sending side was ended, want the end of the data", err)
	}
	// The other direction is still open.
	if _, err := client.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	_ = accepted.SetReadDeadline(time.Now().Add(answerWait))
	if _, err := accepted.Read(make([]byte, 1)); err != nil {
		t.Fatalf("reading after CloseWrite: %v", err)
	}
}

// Close ends an Accept that waits for a place, with the error of a closed
// listener, and may be called again.
func TestCloseEndsAnAcceptThatWaits(t *testing.T) {
	t.Parallel()
	listener, _ := newLimited(t, 1)
	connect(t, listener)
	accept(t, listener)
	waiting := acceptAsync(t, listener)
	requireWaiting(t, waiting, "the one place is taken")

	if err := listener.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case r := <-waiting:
		if !errors.Is(r.err, net.ErrClosed) {
			t.Errorf("Accept returned (%v, %v), want an error that is net.ErrClosed", r.conn, r.err)
		}
	case <-time.After(answerWait):
		t.Fatalf("Accept still waited %s after Close", answerWait)
	}
	_ = listener.Close()
}

// fakeListener returns the results that a test gives it, in order, and
// counts the calls of Accept.
type fakeListener struct {
	results chan acceptResult
	calls   atomic.Int32
}

func (l *fakeListener) Accept() (net.Conn, error) {
	l.calls.Add(1)
	r := <-l.results
	return r.conn, r.err
}

func (l *fakeListener) Close() error { return nil }

func (l *fakeListener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }

// At the limit, Accept does not call the inner Accept: a connection that
// the agent cannot serve stays in the operating system's queue, instead of
// being taken out of it and held.
func TestAcceptAtTheLimitLeavesTheConnectionQueued(t *testing.T) {
	t.Parallel()
	inner := &fakeListener{results: make(chan acceptResult, 1)}
	server, client := net.Pipe()
	t.Cleanup(func() { _ = server.Close(); _ = client.Close() })
	inner.results <- acceptResult{conn: server}
	listener := LimitConnections(inner, 1, slog.New(slog.DiscardHandler))
	t.Cleanup(func() { _ = listener.Close() })

	requireAccepted(t, acceptAsync(t, listener))
	requireWaiting(t, acceptAsync(t, listener), "the one place is taken")
	if calls := inner.calls.Load(); calls != 1 {
		t.Errorf("the inner Accept was called %d times, want once: the second call came without a free place", calls)
	}
}

// An Accept of the inner listener that fails gives its place back at once.
func TestFailedAcceptGivesItsPlaceBack(t *testing.T) {
	t.Parallel()
	inner := &fakeListener{results: make(chan acceptResult, 2)}
	server, client := net.Pipe()
	t.Cleanup(func() { _ = server.Close(); _ = client.Close() })
	inner.results <- acceptResult{err: errors.New("too many open files")}
	inner.results <- acceptResult{conn: server}
	listener := LimitConnections(inner, 1, slog.New(slog.DiscardHandler))
	t.Cleanup(func() { _ = listener.Close() })

	if _, err := listener.Accept(); err == nil {
		t.Fatal("the first Accept did not fail")
	}
	requireAccepted(t, acceptAsync(t, listener))
}

// limitWarnings returns how many warnings about the limit log holds, and
// fails the test unless each is at level WARN and names the limit max.
func limitWarnings(t *testing.T, log *lockedBuffer, max int) int {
	t.Helper()
	lines := logLines(log, `"max_open"`)
	for _, text := range lines {
		var line map[string]any
		if err := json.Unmarshal([]byte(text), &line); err != nil {
			t.Fatal(err)
		}
		if line["level"] != "WARN" || line["max_open"] != float64(max) {
			t.Errorf("the log line is %q, want level WARN and max_open %d", text, max)
		}
	}
	return len(lines)
}

// The agent warns when it reaches the limit, and not again within the
// interval.
func TestLimitWarningIsWrittenOncePerInterval(t *testing.T) {
	t.Parallel()
	listener, log := newLimited(t, 1)
	listener.warnEvery = time.Hour
	connect(t, listener)
	held := accept(t, listener)
	if n := limitWarnings(t, log, 1); n != 0 {
		t.Fatalf("%d warnings below the limit, want none", n)
	}
	connect(t, listener)
	requireWaiting(t, acceptAsync(t, listener), "the one place is taken")
	if n := limitWarnings(t, log, 1); n != 1 {
		t.Fatalf("%d warnings at the limit, want one", n)
	}

	// The waiting Accept takes the place that this frees.
	_ = held.Close()
	connect(t, listener)
	requireWaiting(t, acceptAsync(t, listener), "the one place is taken again")
	if n := limitWarnings(t, log, 1); n != 1 {
		t.Errorf("%d warnings after reaching the limit twice within the interval, want one", n)
	}
}

// Once the interval has passed, reaching the limit is warned of again.
func TestLimitWarningIsWrittenAgainAfterTheInterval(t *testing.T) {
	t.Parallel()
	listener, log := newLimited(t, 1)
	listener.warnEvery = 50 * time.Millisecond
	connect(t, listener)
	held := accept(t, listener)
	connect(t, listener)
	requireWaiting(t, acceptAsync(t, listener), "the one place is taken")
	if n := limitWarnings(t, log, 1); n != 1 {
		t.Fatalf("%d warnings at the limit, want one", n)
	}

	// requireWaiting has let more than the interval pass.
	_ = held.Close()
	connect(t, listener)
	requireWaiting(t, acceptAsync(t, listener), "the one place is taken again")
	if n := limitWarnings(t, log, 1); n != 2 {
		t.Errorf("%d warnings after reaching the limit again after the interval, want two", n)
	}
}

// requireNoAnswer fails the test if the server sends anything on c within
// notYet.
func (c *rawConn) requireNoAnswer(why string) {
	c.t.Helper()
	_ = c.conn.SetReadDeadline(time.Now().Add(notYet))
	_, err := c.reader.Peek(1)
	var timeout net.Error
	if !errors.As(err, &timeout) || !timeout.Timeout() {
		c.t.Fatalf("the server answered or closed (%v), want no answer yet: %s", err, why)
	}
}

// requireOK sends a request on c and requires its answer.
func (c *rawConn) requireOK() {
	c.t.Helper()
	c.send("GET / HTTP/1.1\r\nHost: test\r\n\r\n")
	if response, body := c.body(http.MethodGet); response.StatusCode != http.StatusOK || body != "ok" {
		c.t.Fatalf("status %d with %q, want 200 with ok", response.StatusCode, body)
	}
}

// A request on a connection beyond the limit is answered once a client
// closes a connection that it kept for reuse.
func TestServerAnswersAConnectionBeyondTheLimitOnceAClientClosesOne(t *testing.T) {
	t.Parallel()
	server := startLive(t, http.HandlerFunc(answerOK), Limits{IdleTimeout: time.Minute, StallTimeout: time.Minute, MaxOpen: 1})
	first := server.dial()
	first.requireOK()

	second := server.dial()
	second.send("GET / HTTP/1.1\r\nHost: test\r\n\r\n")
	second.requireNoAnswer("the first connection holds the one place")
	_ = first.conn.Close()
	if response, body := second.body(http.MethodGet); response.StatusCode != http.StatusOK || body != "ok" {
		t.Errorf("status %d with %q, want 200 with ok", response.StatusCode, body)
	}
}

// When the server closes an idle connection itself, its place is given
// back: a client that keeps its connection and never closes it holds the
// place only until the idle limit.
func TestServerAnswersAConnectionBeyondTheLimitOnceItClosesAnIdleOne(t *testing.T) {
	t.Parallel()
	server := startLive(t, http.HandlerFunc(answerOK), Limits{IdleTimeout: notYet, StallTimeout: time.Minute, MaxOpen: 1})
	first := server.dial()
	first.requireOK()

	second := server.dial()
	second.requireOK()
	first.requireClosed("it was idle for longer than the limit")
}

// Deadlines reach the accepted connection through the limit: a request body
// that stalls is still answered with 408.
func TestStalledBodyIsAnsweredThroughTheLimit(t *testing.T) {
	t.Parallel()
	limits := stallLimits
	limits.MaxOpen = 1
	server := startLive(t, newTestAPI(t).handler, limits)
	c := server.dial()
	c.send("POST /v1/processes HTTP/1.1\r\nHost: test\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{\"")
	response, body := c.body(http.MethodPost)
	var answer errorBody
	_ = json.Unmarshal([]byte(body), &answer)
	if response.StatusCode != http.StatusRequestTimeout || answer.Error.Code != codeRequestTimeout {
		t.Errorf("status %d with %q, want 408 with the code %s", response.StatusCode, body, codeRequestTimeout)
	}
}
