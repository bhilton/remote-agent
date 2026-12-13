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
	"strings"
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
// still. Those speak to the agent over a plain connection, and their
// responses do not pass through the transport that checks every other
// response against the API description.

// answerWait is how long a case waits for the agent to act on a limit of a
// second. A case that runs into it has failed.
const answerWait = 20 * time.Second

// idleLimit gives an agent a short idle limit, so that a case does not wait
// for the default.
func idleLimit(seconds int) setupOption {
	return withSetting("connections", map[string]any{"idle_timeout_seconds": seconds})
}

// plainConnection is one connection to an agent that a case writes to and
// reads from itself.
type plainConnection struct {
	t      *testing.T
	conn   net.Conn
	reader *bufio.Reader
	// host is what the Host header of a request must say.
	host string
}

func connectTo(t *testing.T, agent *Agent) *plainConnection {
	t.Helper()
	host := strings.TrimPrefix(agent.BaseURL, "http://")
	conn, err := net.DialTimeout("tcp", host, answerWait)
	if err != nil {
		t.Fatalf("connecting to the agent: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return &plainConnection{t: t, conn: conn, reader: bufio.NewReader(conn), host: host}
}

// send writes text to the connection as it is.
func (c *plainConnection) send(format string, args ...any) {
	c.t.Helper()
	if _, err := fmt.Fprintf(c.conn, format, args...); err != nil {
		c.t.Fatalf("writing to the agent: %v", err)
	}
}

// response reads the head of the next response, and fails the case when
// none arrives in time.
func (c *plainConnection) response(method string) *http.Response {
	c.t.Helper()
	_ = c.conn.SetReadDeadline(time.Now().Add(answerWait))
	response, err := http.ReadResponse(c.reader, &http.Request{Method: method})
	if err != nil {
		c.t.Fatalf("the agent sent no response within %s: %v", answerWait, err)
	}
	return response
}

// requireClosed fails the case unless the agent closes the connection
// without sending anything more.
func (c *plainConnection) requireClosed(why string) {
	c.t.Helper()
	_ = c.conn.SetReadDeadline(time.Now().Add(answerWait))
	_, err := c.reader.ReadByte()
	var timeout net.Error
	switch {
	case err == nil:
		c.t.Errorf("the agent sent more on a connection that it was to close: %s", why)
	case errors.As(err, &timeout) && timeout.Timeout():
		c.t.Errorf("the agent kept the connection open for %s: %s", answerWait, why)
	}
}

// requireNoAnswer fails the case when the agent sends anything, or closes
// the connection, within the time given.
func (c *plainConnection) requireNoAnswer(within time.Duration, why string) {
	c.t.Helper()
	_ = c.conn.SetReadDeadline(time.Now().Add(within))
	_, err := c.reader.Peek(1)
	var timeout net.Error
	if !errors.As(err, &timeout) || !timeout.Timeout() {
		c.t.Fatalf("the agent answered or closed the connection within %s (%v): %s", within, err, why)
	}
}

// A connection that a client keeps open and no longer uses is closed by the
// agent.
func TestIdleConnectionIsClosed(t *testing.T) {
	covers(t, "ADR 0042")
	t.Parallel()
	agent := startAgent(t, idleLimit(1))
	c := connectTo(t, agent)
	c.send("GET /v1/agent HTTP/1.1\r\nHost: %s\r\n\r\n", c.host)
	response := c.response(http.MethodGet)
	if _, err := io.Copy(io.Discard, response.Body); err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("the request on the connection was answered with status %d (%v)", response.StatusCode, err)
	}
	c.requireClosed("it has been idle for far longer than the limit of one second")
}

// An upload is a request in progress, and not an idle connection, also
// while none of its bytes arrive. One that stands still for several times
// the idle limit and then goes on is accepted.
func TestUploadThatStandsStillOutlastsTheIdleLimit(t *testing.T) {
	covers(t, "FILE-1", "ADR 0042")
	t.Parallel()
	agent := startAgent(t, idleLimit(1))
	path := filepath.Join(t.TempDir(), "slow.txt")
	const first, rest = "0123456789", "abcdefghij"
	c := connectTo(t, agent)
	c.send("PUT /v1/files/content?path=%s HTTP/1.1\r\nHost: %s\r\nContent-Type: application/octet-stream\r\nContent-Length: %d\r\n\r\n%s",
		url.QueryEscape(path), c.host, len(first)+len(rest), first)
	c.requireNoAnswer(3*time.Second, "the upload is not complete, and the agent sets no time limit on one")
	c.send("%s", rest)

	response := c.response(http.MethodPut)
	defer response.Body.Close()
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("the upload was answered with status %d, want 201", response.StatusCode)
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
	agent := startAgent(t, idleLimit(1))
	gate := newGate(t)
	started := startProcess(t, agent, client.StartRequest{Argv: steps("await:"+gate.path, "line:done")})
	waited := make(chan *client.Process, 1)
	go func() {
		p, err := agent.Client.Process(context.Background(), started.ID, client.ProcessOptions{Wait: true, WaitTimeout: 30 * time.Second})
		if err != nil {
			t.Errorf("the wait for the process was ended: %v", err)
		}
		waited <- p
	}()
	// Nothing moves on either request for three seconds.
	time.AfterFunc(3*time.Second, gate.open)

	if got := readOutput(t, agent, started.ID, client.Stdout, client.OutputOptions{Follow: true}); got != "done\n" {
		t.Errorf("the followed output is %q, want %q", got, "done\n")
	}
	if p := <-waited; p == nil || p.State != client.StateFinished {
		t.Errorf("the wait returned %+v, want the finished process", p)
	}
}
