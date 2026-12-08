package acceptance

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

// The cases here hold a connection in a state that no HTTP client library
// gets into by itself: idle, or in the middle of a request that stands
// still. They therefore speak to the agent over a plain connection, and
// their responses do not pass through the transport that checks every other
// response against the API description.

// answerWait is how long a case waits for the agent to act on a limit of a
// second or two. A case that runs into it has failed.
const answerWait = 20 * time.Second

// connectionLimits gives an agent short limits on connections
// (ADR 0035), so that a case does not wait for the defaults.
func connectionLimits(idleSeconds, stallSeconds int) setupOption {
	return withSetting("connections", map[string]any{
		"idle_timeout_seconds":  idleSeconds,
		"stall_timeout_seconds": stallSeconds,
	})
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

// errorCode reads a response that must be an error of the agent and returns
// its status and code.
func (c *plainConnection) errorCode(method string) (status int, code string) {
	c.t.Helper()
	response := c.response(method)
	defer response.Body.Close()
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		c.t.Fatalf("the response with status %d has no error body: %v", response.StatusCode, err)
	}
	return response.StatusCode, body.Error.Code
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

// askForAgent sends a request for the agent's description and leaves the
// answer on the connection.
func (c *plainConnection) askForAgent() {
	c.t.Helper()
	c.send("GET /v1/agent HTTP/1.1\r\nHost: %s\r\n\r\n", c.host)
}

// requireAgentAnswer reads the answer to askForAgent, and leaves the
// connection open for another request.
func (c *plainConnection) requireAgentAnswer() {
	c.t.Helper()
	response := c.response(http.MethodGet)
	if _, err := io.Copy(io.Discard, response.Body); err != nil || response.StatusCode != http.StatusOK {
		c.t.Fatalf("the request on the connection was answered with status %d (%v)", response.StatusCode, err)
	}
}

// limitWarnings returns the warnings in the agent's log that carry the
// field max_open, which is how the agent says that it reached the limit on
// open connections.
func limitWarnings(t *testing.T, agent *Agent) []map[string]any {
	t.Helper()
	logDir := filepath.Join(agent.StateDir, "agent", "log")
	var found []map[string]any
	for _, name := range fileNames(t, logDir) {
		for _, line := range readLogLines(t, filepath.Join(logDir, name)) {
			if _, ok := line["max_open"]; ok && line["level"] == "WARN" {
				found = append(found, line)
			}
		}
	}
	return found
}

// A connection that a client keeps open and no longer uses is closed by the
// agent.
func TestIdleConnectionIsClosed(t *testing.T) {
	covers(t, "ADR 0035")
	t.Parallel()
	agent := startAgent(t, connectionLimits(1, 60))
	c := connectTo(t, agent)
	c.askForAgent()
	c.requireAgentAnswer()
	c.requireClosed("it has been idle for far longer than the limit of one second")
}

// An upload that stops arriving is ended: the agent answers that it waited
// too long, closes the connection and leaves nothing on disk.
func TestUploadThatStallsIsEnded(t *testing.T) {
	covers(t, "FILE-1", "ADR 0035")
	t.Parallel()
	agent := startAgent(t, connectionLimits(120, 1))
	dir := t.TempDir()
	c := connectTo(t, agent)
	c.send("PUT /v1/files/content?path=%s HTTP/1.1\r\nHost: %s\r\nContent-Type: application/octet-stream\r\nContent-Length: 100\r\n\r\nabc",
		url.QueryEscape(filepath.Join(dir, "dump.bin")), c.host)

	if status, code := c.errorCode(http.MethodPut); status != http.StatusRequestTimeout || code != "request_timeout" {
		t.Errorf("the stalled upload was answered with status %d and the code %q, want 408 and request_timeout", status, code)
	}
	c.requireClosed("the rest of the body can never be told from a new request")
	if in := namesIn(t, dir); len(in) != 0 {
		t.Errorf("the directory holds %q after the upload was ended, want nothing", in)
	}
}

// A start request whose body stops arriving is ended in the same way, and
// starts nothing.
func TestStartRequestThatStallsIsEnded(t *testing.T) {
	covers(t, "PROC-1", "ADR 0035")
	t.Parallel()
	agent := startAgent(t, connectionLimits(120, 1))
	c := connectTo(t, agent)
	c.send("POST /v1/processes HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{\"argv\":", c.host)

	if status, code := c.errorCode(http.MethodPost); status != http.StatusRequestTimeout || code != "request_timeout" {
		t.Errorf("the stalled start request was answered with status %d and the code %q, want 408 and request_timeout", status, code)
	}
	c.requireClosed("the rest of the body can never be told from a new request")
	processes, err := agent.Client.Processes(context.Background(), client.ProcessFilter{})
	if err != nil || len(processes) != 0 {
		t.Errorf("the agent lists %d processes (%v), want none", len(processes), err)
	}
}

// The limit is on standing still, not on how long an upload takes. One that
// arrives slowly, in pieces that are each in time, is accepted although it
// takes longer than the limit.
func TestSlowUploadThatKeepsArrivingIsAccepted(t *testing.T) {
	covers(t, "FILE-1", "ADR 0035")
	t.Parallel()
	agent := startAgent(t, connectionLimits(120, 2))
	path := filepath.Join(t.TempDir(), "slow.txt")
	const piece, pieces = "0123456789", 6
	c := connectTo(t, agent)
	c.send("PUT /v1/files/content?path=%s HTTP/1.1\r\nHost: %s\r\nContent-Type: application/octet-stream\r\nContent-Length: %d\r\n\r\n",
		url.QueryEscape(path), c.host, len(piece)*pieces)
	// Three seconds in all, against a limit of two.
	for range pieces {
		time.Sleep(500 * time.Millisecond)
		c.send("%s", piece)
	}

	response := c.response(http.MethodPut)
	defer response.Body.Close()
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("the slow upload was answered with status %d, want 201", response.StatusCode)
	}
	requireLocal(t, path, strings.Repeat(piece, pieces))
}

// A download whose client stops reading is ended: the agent does not wait
// for ever to send the rest. The client finds a response that broke off.
func TestDownloadToAClientThatStopsReadingIsEnded(t *testing.T) {
	covers(t, "FILE-2", "ADR 0035")
	t.Parallel()
	agent := startAgent(t, connectionLimits(120, 1))
	// Larger than what the operating system holds for a connection in its
	// own buffers, so that the agent has to wait for the client.
	const size = 128 << 20
	path := filepath.Join(t.TempDir(), "large.bin")
	writeLocal(t, path, "")
	if err := os.Truncate(path, size); err != nil {
		t.Fatal(err)
	}
	c := connectTo(t, agent)
	c.send("GET /v1/files/content?path=%s HTTP/1.1\r\nHost: %s\r\n\r\n", url.QueryEscape(path), c.host)
	response := c.response(http.MethodGet)
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || response.ContentLength != size {
		t.Fatalf("the download was answered with status %d and a length of %d, want 200 and %d", response.StatusCode, response.ContentLength, size)
	}

	// The client reads nothing for several times the limit of one second,
	// and then takes whatever is still there.
	time.Sleep(4 * time.Second)
	_ = c.conn.SetReadDeadline(time.Now().Add(answerWait))
	received, err := io.Copy(io.Discard, response.Body)
	if received == size {
		t.Fatalf("the agent delivered all %d bytes: it waited for a client that had stopped reading for four seconds", received)
	}
	if err == nil {
		t.Errorf("the response ended after %d of %d bytes without an error", received, int64(size))
	}
}

// A request that waits is not a transfer that stalls. Captured output that
// is followed while the process is silent, and a wait for that process,
// both last far longer than the limits and end the way they should.
func TestQuietRequestsOutlastTheLimits(t *testing.T) {
	covers(t, "PROC-4", "LOG-1", "ADR 0035")
	t.Parallel()
	agent := startAgent(t, connectionLimits(1, 1))
	gate := newGate(t)
	started := startProcess(t, agent, client.StartRequest{Argv: steps("await:"+gate.path, "line:done")})
	waited := make(chan *client.Process, 1)
	go func() {
		p, err := agent.Client.WaitProcess(context.Background(), started.ID, 30*time.Second)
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

// The agent has no more connections open at a time than the limit says. One
// that comes on top is not refused: it waits, and is served as soon as
// another one is closed. The agent says in its log that it reached the
// limit, and says it once.
func TestConnectionBeyondTheLimitWaitsForAPlace(t *testing.T) {
	covers(t, "ADR 0035")
	t.Parallel()
	const limit = 3
	agent := startAgent(t, withSetting("connections", map[string]any{"max_open": limit}))
	// The connection on which the suite saw the agent come up would hold one
	// of the places. From here on the case uses connections of its own only.
	agent.HTTP.CloseIdleConnections()

	held := make([]*plainConnection, limit)
	for i := range held {
		held[i] = connectTo(t, agent)
		held[i].askForAgent()
		held[i].requireAgentAnswer()
	}
	late := connectTo(t, agent)
	late.askForAgent()
	late.requireNoAnswer(2*time.Second, fmt.Sprintf("%d connections are open already, which is the limit", limit))

	_ = held[0].conn.Close()
	late.requireAgentAnswer()

	// The agent is at the limit for the second time now, within the same
	// minute, and that is no second warning.
	warnings := limitWarnings(t, agent)
	if len(warnings) != 1 {
		t.Fatalf("the agent's log has %d warnings about the limit, want one: %v", len(warnings), warnings)
	}
	if got, _ := warnings[0]["max_open"].(float64); got != limit {
		t.Errorf("the warning names the limit %v, want %d", warnings[0]["max_open"], limit)
	}
}
