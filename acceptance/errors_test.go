package acceptance

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

// cutShortTransport sends a request whose body ends before the length it
// announced: the client stops sending and keeps listening for the answer.
// net/http cannot send such a request, so this writes it to a connection of
// its own.
type cutShortTransport struct {
	// missing is how many bytes the announced length is ahead of the body.
	missing int
}

// RoundTrip implements http.RoundTripper.
func (c cutShortTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	body, err := io.ReadAll(request.Body)
	if err != nil {
		return nil, err
	}
	conn, err := net.DialTimeout("tcp", request.URL.Host, 10*time.Second)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	_, err = fmt.Fprintf(conn, "%s %s HTTP/1.1\r\nHost: %s\r\nContent-Length: %d\r\n\r\n%s",
		request.Method, request.URL.RequestURI(), request.URL.Host, len(body)+c.missing, body)
	if err != nil {
		return nil, err
	}
	// Only the sending half is closed, so that the answer can still arrive.
	if err := conn.(*net.TCPConn).CloseWrite(); err != nil {
		return nil, err
	}
	response, err := http.ReadResponse(bufio.NewReader(conn), request)
	if err != nil {
		return nil, err
	}
	answer, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, err
	}
	response.Body = io.NopCloser(bytes.NewReader(answer))
	return response, nil
}

// errorsInLog returns the lines of the agent's log that have the level
// ERROR. The agent writes such a line before it answers the request that
// caused it, so a case can look as soon as it has the answer.
func errorsInLog(t *testing.T, agent *Agent) []map[string]any {
	t.Helper()
	logDir := filepath.Join(agent.StateDir, "agent", "log")
	var found []map[string]any
	for _, name := range fileNames(t, logDir) {
		for _, line := range readLogLines(t, filepath.Join(logDir, name)) {
			if line["level"] == "ERROR" {
				found = append(found, line)
			}
		}
	}
	return found
}

// An upload that ends before all of it arrived is refused as a request. It
// is not a failure of the agent, changes nothing on disk and is not an error
// in the agent's log.
func TestUploadCutShortIsRefusedAndNotTheAgentsFailure(t *testing.T) {
	covers(t, "FILE-1", "OPS-3", "ADR 0032")
	t.Parallel()
	agent := startAgent(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "data.bin")
	writeLocal(t, path, "before")

	// The answer is checked against the API description like every other.
	api, err := loadAPIDocument()
	if err != nil {
		t.Fatalf("loading the API description: %v", err)
	}
	sender := &http.Client{Transport: &checkedTransport{report: t, api: api, next: cutShortTransport{missing: 97}}}
	request, err := http.NewRequest(http.MethodPut, agent.BaseURL+"/v1/files/content?path="+url.QueryEscape(path), strings.NewReader("abc"))
	if err != nil {
		t.Fatal(err)
	}
	response, err := sender.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	answer, _ := io.ReadAll(response.Body)
	if response.StatusCode != http.StatusBadRequest || !strings.Contains(string(answer), `"code":"invalid_request"`) {
		t.Errorf("got status %d with %s, want 400 with the code invalid_request", response.StatusCode, answer)
	}
	requireLocal(t, path, "before")
	if got := namesIn(t, dir); len(got) != 1 {
		t.Errorf("the directory holds %v, want only the file", got)
	}
	if found := errorsInLog(t, agent); len(found) != 0 {
		t.Errorf("the agent logged errors for a failure of the client: %v", found)
	}
}

// A path with a name that the file system cannot hold is refused as a
// request, whatever the operation.
func TestNameTheFileSystemRefusesIsAnInvalidRequest(t *testing.T) {
	covers(t, "FILE-1", "ADR 0032")
	t.Parallel()
	agent := startAgent(t)
	// A character Windows reserves, and elsewhere a name longer than a file
	// system holds.
	name := strings.Repeat("n", 300)
	if runtime.GOOS == "windows" {
		name = "a|b"
	}
	path := filepath.Join(t.TempDir(), name)
	ctx := context.Background()

	_, err := agent.Client.StatFile(ctx, path)
	requireErrorCode(t, err, http.StatusBadRequest, "invalid_request")
	_, _, err = agent.Client.WriteFile(ctx, path, strings.NewReader("abc"), client.WriteFileOptions{})
	requireErrorCode(t, err, http.StatusBadRequest, "invalid_request")
	_, _, err = agent.Client.MakeDirectory(ctx, path)
	requireErrorCode(t, err, http.StatusBadRequest, "invalid_request")
	if found := errorsInLog(t, agent); len(found) != 0 {
		t.Errorf("the agent logged errors for a request that is wrong: %v", found)
	}
}

// When the agent itself fails, the client is told that it did and no more:
// the reason names the agent's own files and is in the agent's log.
func TestAgentsOwnFailureDoesNotShowTheStateLocation(t *testing.T) {
	covers(t, "OPS-3", "ADR 0012")
	t.Parallel()
	agent := startAgent(t)
	// A file where the directory of the processes belongs. No process can
	// be recorded then, and the operating system's error names the path.
	processes := filepath.Join(agent.StateDir, "processes")
	if err := os.RemoveAll(processes); err != nil {
		t.Fatal(err)
	}
	writeLocal(t, processes, "in the way")

	_, _, err := agent.Client.StartProcess(context.Background(), client.StartRequest{Argv: steps("exit:0")})
	requireErrorCode(t, err, http.StatusInternalServerError, "internal")
	var response *client.Error
	if errors.As(err, &response) && strings.Contains(response.Message, filepath.Base(agent.StateDir)) {
		t.Errorf("the message %q shows the state location", response.Message)
	}
	found := errorsInLog(t, agent)
	if len(found) != 1 || !strings.Contains(fmt.Sprint(found[0]["error"]), processes) {
		t.Errorf("the agent's log holds the errors %v, want one that names %s", found, processes)
	}
}
