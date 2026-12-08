package server

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// The tests of the limits on connections run a real server on a real
// socket: the limits are deadlines on the connection, and a recorder has
// none.

// answerWait is how long a test waits for the server to act on a limit of
// a few hundred milliseconds. A test that runs into it has failed.
const answerWait = 5 * time.Second

// lockedBuffer is a log destination that a test reads while the server
// writes to it.
type lockedBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *lockedBuffer) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(data)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}

// liveServer is a server from NewServer that listens on the loopback
// address, through LimitConnections when the limits set MaxOpen.
type liveServer struct {
	t       *testing.T
	address string
	log     *lockedBuffer
}

func startLive(t *testing.T, handler http.Handler, limits Limits) *liveServer {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	log := &lockedBuffer{}
	logger := slog.New(slog.NewJSONHandler(log, nil))
	srv := NewServer(handler, logger, limits)
	// As the agent does it; a test that sets no MaxOpen serves on the
	// plain listener.
	served := listener
	if limits.MaxOpen > 0 {
		served = LimitConnections(listener, limits.MaxOpen, logger)
	}
	go func() { _ = srv.Serve(served) }()
	t.Cleanup(func() { _ = srv.Close() })
	return &liveServer{t: t, address: listener.Addr().String(), log: log}
}

// rawConn is one connection that a test writes to and reads from itself,
// so that it can hold the connection in states that no HTTP client gets
// into by itself.
type rawConn struct {
	t      *testing.T
	conn   net.Conn
	reader *bufio.Reader
}

func (s *liveServer) dial() *rawConn {
	s.t.Helper()
	conn, err := net.DialTimeout("tcp", s.address, answerWait)
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { _ = conn.Close() })
	return &rawConn{t: s.t, conn: conn, reader: bufio.NewReader(conn)}
}

func (c *rawConn) send(format string, args ...any) {
	c.t.Helper()
	if _, err := fmt.Fprintf(c.conn, format, args...); err != nil {
		c.t.Fatalf("writing to the server: %v", err)
	}
}

// response reads the head of the next response.
func (c *rawConn) response(method string) *http.Response {
	c.t.Helper()
	_ = c.conn.SetReadDeadline(time.Now().Add(answerWait))
	response, err := http.ReadResponse(c.reader, &http.Request{Method: method})
	if err != nil {
		c.t.Fatalf("no response within %s: %v", answerWait, err)
	}
	return response
}

// body reads the next response whole and returns its status and body.
func (c *rawConn) body(method string) (*http.Response, string) {
	c.t.Helper()
	response := c.response(method)
	defer response.Body.Close()
	content, err := io.ReadAll(response.Body)
	if err != nil {
		c.t.Fatalf("reading the body of a response with status %d: %v", response.StatusCode, err)
	}
	return response, string(content)
}

// requireClosed fails the test unless the server closes the connection
// without sending anything more.
func (c *rawConn) requireClosed(why string) {
	c.t.Helper()
	_ = c.conn.SetReadDeadline(time.Now().Add(answerWait))
	_, err := c.reader.ReadByte()
	var timeout net.Error
	switch {
	case err == nil:
		c.t.Errorf("the server sent more on a connection that it was to close: %s", why)
	case errors.As(err, &timeout) && timeout.Timeout():
		c.t.Errorf("the server kept the connection open for %s: %s", answerWait, why)
	}
}

func answerOK(w http.ResponseWriter, _ *http.Request) {
	_, _ = io.WriteString(w, "ok")
}

// A connection that no request uses is closed after the idle limit.
func TestIdleConnectionIsClosed(t *testing.T) {
	t.Parallel()
	server := startLive(t, http.HandlerFunc(answerOK), Limits{IdleTimeout: 300 * time.Millisecond, StallTimeout: time.Minute})
	c := server.dial()
	c.send("GET / HTTP/1.1\r\nHost: test\r\n\r\n")
	if response, body := c.body(http.MethodGet); response.StatusCode != http.StatusOK || body != "ok" {
		t.Fatalf("status %d with %q, want 200 with ok", response.StatusCode, body)
	}
	c.requireClosed("it was idle for far longer than the limit")
}

// The server has no limit on a whole request or a whole response. Either
// would end every large transfer on a slow link, every wait for a process
// and every follow, whatever the stall limit says (ADR 0035).
func TestServerHasNoLimitOnAWholeRequestOrResponse(t *testing.T) {
	limits := Limits{IdleTimeout: 7 * time.Second, StallTimeout: 3 * time.Second}
	srv := NewServer(http.HandlerFunc(answerOK), slog.New(slog.DiscardHandler), limits)
	if srv.ReadTimeout != 0 || srv.WriteTimeout != 0 {
		t.Errorf("ReadTimeout = %s and WriteTimeout = %s, want neither", srv.ReadTimeout, srv.WriteTimeout)
	}
	if srv.IdleTimeout != limits.IdleTimeout || srv.ReadHeaderTimeout != readHeaderTimeout {
		t.Errorf("IdleTimeout = %s and ReadHeaderTimeout = %s, want %s and %s",
			srv.IdleTimeout, srv.ReadHeaderTimeout, limits.IdleTimeout, readHeaderTimeout)
	}
	if srv.ErrorLog == nil {
		t.Error("the server's own messages go nowhere")
	}
}

// logLines returns the lines of a log that contain text.
func logLines(log *lockedBuffer, text string) []string {
	var found []string
	for line := range strings.Lines(log.String()) {
		if strings.Contains(line, text) {
			found = append(found, line)
		}
	}
	return found
}
