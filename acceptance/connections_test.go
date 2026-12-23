package acceptance

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

// The agent closes a connection that no request uses, and sets no other
// time limit on a connection (ADR 0042). The cases here show both: the idle
// connection that is closed, and requests that stand still for several
// times the idle limit and are not ended.
//
// Some of them hold a connection in a state that no HTTP client library
// gets into by itself: idle, or in the middle of a request that stands
// still. Those write directly to the connection and check the response
// against the same API description as the transport.

// answerWait is how long a case waits for the agent to act on a limit of a
// second. A case that runs into it has failed.
const answerWait = 20 * time.Second

// idleLimit gives an agent a short idle limit, so that a case does not wait
// for the default.
func idleLimit(seconds int) setupOption {
	return withSetting("connections", map[string]any{"idle_timeout_seconds": seconds})
}

// rawConnection is one connection to an agent that a case writes to and
// reads from itself.
type rawConnection struct {
	t       *testing.T
	conn    net.Conn
	reader  *bufio.Reader
	w       *observation
	request *http.Request
}

func connectTo(t *testing.T, mode agentMode, method, target string) *rawConnection {
	t.Helper()
	request, err := http.NewRequest(method, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	w := observeOnce(caseContext(t), *requestLimit, answerWait)
	t.Cleanup(w.cancel)
	conn, err := mode.dial(w.ctx, request.Host)
	if err != nil {
		t.Fatalf("connecting to %s (%s): %v", request.Host, w, err)
	}
	stop := context.AfterFunc(caseContext(t), func() { conn.Close() })
	t.Cleanup(func() { stop(); conn.Close() })
	c := &rawConnection{t: t, conn: conn, reader: bufio.NewReader(conn), request: request, w: w}
	c.phase()
	end, _ := c.w.ctx.Deadline()
	if err := conn.SetWriteDeadline(end); err != nil {
		t.Fatal(err)
	}
	return c
}

func (c *rawConnection) phase() {
	if *requestLimit == 0 {
		c.w = observeOnce(caseContext(c.t), 0, answerWait)
		c.t.Cleanup(c.w.cancel)
	}
}

func (c *rawConnection) readUntil(end time.Time) {
	c.phase()
	limit, _ := c.w.ctx.Deadline()
	if end.IsZero() || limit.Before(end) {
		end = limit
	}
	if err := c.conn.SetReadDeadline(end); err != nil {
		c.t.Fatal(err)
	}
}

// send writes text to the connection as it is.
func (c *rawConnection) send(format string, args ...any) {
	c.t.Helper()
	if _, err := fmt.Fprintf(c.conn, format, args...); err != nil {
		c.t.Fatalf("writing to %s (%s): %v", c.request.URL, c.w, err)
	}
}

// status reads the entire response so that the next read tests for closure.
func (c *rawConnection) status() int {
	c.t.Helper()
	c.readUntil(time.Time{})
	status, err := readRawStatus(c.reader, c.request)
	if err != nil {
		c.t.Fatalf("%s %s (%s): %v", c.request.Method, c.request.URL, c.w, err)
	}
	return status
}

func readRawStatus(reader *bufio.Reader, request *http.Request) (int, error) {
	response, err := http.ReadResponse(reader, request)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return 0, err
	}
	api, err := loadAPIDocument()
	if err != nil {
		return 0, err
	}
	return response.StatusCode, api.check(request, response.StatusCode, response.Header, body)
}

// requireClosed fails the case unless the agent closes the connection
// without sending anything more.
func (c *rawConnection) requireClosed(why string) {
	c.t.Helper()
	c.readUntil(time.Time{})
	_, err := c.reader.ReadByte()
	var timeout net.Error
	switch {
	case err == nil:
		c.t.Errorf("the agent sent more on a connection that it was to close: %s", why)
	case c.w.expired() || errors.As(err, &timeout) && timeout.Timeout():
		c.t.Errorf("the agent kept the connection open (%s): %s", c.w, why)
	}
}

// requireNoAnswer fails the case when the agent sends anything, or closes
// the connection, within the time given.
func (c *rawConnection) requireNoAnswer(within time.Duration, why string) {
	c.t.Helper()
	c.readUntil(time.Now().Add(within))
	_, err := c.reader.Peek(1)
	var timeout net.Error
	if c.w.expired() {
		c.t.Fatalf("observing %s (%s): %v", c.request.URL, c.w, err)
	}
	if !errors.As(err, &timeout) || !timeout.Timeout() {
		c.t.Fatalf("the agent answered or closed the connection within %s (%v): %s", within, err, why)
	}
}

// A connection that a client keeps open and no longer uses is closed by the
// agent.
func TestIdleConnectionIsClosed(t *testing.T) {
	covers(t, "ADR 0042")
	t.Parallel()
	bothModes(t, idleConnectionIsClosed)
}

func idleConnectionIsClosed(t *testing.T, mode agentMode) {
	agent := mode.start(t, idleLimit(1))
	c := connectTo(t, mode, http.MethodGet, agent.BaseURL+"/v1/agent")
	if err := c.request.Write(c.conn); err != nil {
		t.Fatalf("writing %s (%s): %v", c.request.URL, c.w, err)
	}
	if status := c.status(); status != http.StatusOK {
		t.Fatalf("the request on the connection was answered with status %d", status)
	}
	c.requireClosed("it has been idle for far longer than the limit of one second")
}

// An upload is a request in progress, and not an idle connection, also
// while none of its bytes arrive. One that stands still for several times
// the idle limit and then goes on is accepted.
func TestUploadThatStandsStillOutlastsTheIdleLimit(t *testing.T) {
	covers(t, "FILE-1", "ADR 0042")
	t.Parallel()
	bothModes(t, uploadThatStandsStillOutlastsTheIdleLimit)
}

func uploadThatStandsStillOutlastsTheIdleLimit(t *testing.T, mode agentMode) {
	agent := mode.start(t, idleLimit(1))
	path := filepath.Join(t.TempDir(), "slow.txt")
	const first, rest = "0123456789", "abcdefghij"
	c := connectTo(t, mode, http.MethodPut, agent.BaseURL+"/v1/files/content?path="+url.QueryEscape(path))
	c.send("%s %s HTTP/1.1\r\nHost: %s\r\nContent-Type: application/octet-stream\r\nContent-Length: %d\r\n\r\n%s",
		c.request.Method, c.request.URL.RequestURI(), c.request.Host, len(first)+len(rest), first)
	c.requireNoAnswer(3*time.Second, "the upload is not complete, and the agent sets no time limit on one")
	c.send("%s", rest)

	if status := c.status(); status != http.StatusCreated {
		t.Fatalf("the upload was answered with status %d, want 201", status)
	}
	requireLocal(t, path, first+rest)
}

// A request that waits is not an idle connection either. Captured output
// that is followed while the process is silent, and a wait for that
// process, both last several times the idle limit and end the way they
// should.
func TestQuietRequestsOutlastTheIdleLimit(t *testing.T) {
	covers(t, "PROC-4", "PROC-9", "LOG-1", "ADR 0042")
	t.Parallel()
	bothModes(t, quietRequestsOutlastTheIdleLimit)
}

func quietRequestsOutlastTheIdleLimit(t *testing.T, mode agentMode) {
	agent := mode.start(t, idleLimit(1))
	gate := newGate(t)
	started := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: steps("await:"+gate.path, "line:done")})
	waited := make(chan *client.Process, 1)
	ctx, cancel := context.WithCancel(caseContext(t))
	done := make(chan struct{})
	go func() {
		defer close(done)
		p, err := agent.Client.Process(ctx, started.ID, client.ProcessOptions{Wait: true, WaitTimeout: 30 * time.Second})
		if err != nil {
			t.Errorf("the wait for the process was ended: %v", err)
		}
		waited <- p
	}()
	// Nothing moves on either request for three seconds.
	stop := gate.openAfter(3 * time.Second)
	defer func() {
		cancel()
		stop()
		<-done
	}()

	if got := readOutput(t, agent, started.ID, client.Stdout, client.OutputOptions{Follow: true}); got != "done\n" {
		t.Errorf("the followed output is %q, want %q", got, "done\n")
	}
	if p := <-waited; p == nil || p.State != client.StateFinished {
		t.Errorf("the wait returned %+v, want the finished process", p)
	}
}
