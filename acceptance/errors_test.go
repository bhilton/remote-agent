package acceptance

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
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
	mode agentMode
	// missing is how many bytes the announced length is ahead of the body.
	missing int
}

// RoundTrip implements http.RoundTripper.
func (c cutShortTransport) RoundTrip(request *http.Request) (resp *http.Response, err error) {
	body, err := io.ReadAll(request.Body)
	if err != nil {
		return nil, err
	}
	w := observeOnce(request.Context(), *requestLimit, 10*time.Second)
	defer w.cancel()
	conn, err := c.mode.dial(w.ctx, request.URL.Host)
	if err != nil {
		return nil, fmt.Errorf("dial (%s): %w", w, err)
	}
	defer conn.Close()
	if *requestLimit == 0 {
		w = observeOnce(request.Context(), 0, 30*time.Second)
		defer w.cancel()
	}
	end, _ := w.ctx.Deadline()
	if err := conn.SetDeadline(end); err != nil {
		return nil, err
	}
	stop := context.AfterFunc(w.ctx, func() { conn.Close() })
	defer stop()
	defer func() {
		if err != nil {
			err = fmt.Errorf("short upload (%s): %w", w, err)
		}
	}()
	// Keep the upload's media type so only the short body explains a refusal.
	_, err = fmt.Fprintf(conn, "%s %s HTTP/1.1\r\nHost: %s\r\nContent-Type: %s\r\nContent-Length: %d\r\n\r\n%s",
		request.Method, request.URL.RequestURI(), request.URL.Host, request.Header.Get("Content-Type"), len(body)+c.missing, body)
	if err != nil {
		return nil, err
	}
	// Only the sending half is closed, so that the answer can still arrive.
	if err := conn.CloseWrite(); err != nil {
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

// An incomplete upload leaves the destination unchanged. The agent
// refuses the request without logging it as an agent failure.
func TestUploadCutShortIsRefusedAndNotTheAgentsFailure(t *testing.T) {
	covers(t, "FILE-1", "OPS-3", "ADR 0032")
	t.Parallel()
	bothModes(t, uploadCutShortIsRefusedAndNotTheAgentsFailure)
}

func uploadCutShortIsRefusedAndNotTheAgentsFailure(t *testing.T, mode agentMode) {
	agent := mode.start(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "data.bin")
	writeLocal(t, path, "before")

	// The answer is checked against the API description like every other.
	api, err := loadAPIDocument()
	if err != nil {
		t.Fatalf("loading the API description: %v", err)
	}
	sender := &http.Client{Transport: &checkedTransport{report: t, api: api, next: cutShortTransport{mode: mode, missing: 97}}}
	uploader, err := client.New(agent.BaseURL, client.WithHTTPClient(sender))
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{path, filepath.Join(dir, "new.bin")} {
		_, _, err := uploader.WriteFile(caseContext(t), target, strings.NewReader("abc"), client.WriteFileOptions{})
		requireErrorCode(t, err, http.StatusBadRequest, "invalid_request")
		requireLocal(t, path, "before")
		if got := namesIn(t, dir); len(got) != 1 || got[0] != "data.bin" {
			t.Errorf("after the upload to %s the directory holds %q, want only data.bin", target, got)
		}
	}
	// Missing parents may be shared with a concurrent upload. Only the
	// partial file belongs to the failed request.
	nested := filepath.Join(dir, "new", "input")
	_, _, err = uploader.WriteFile(caseContext(t), filepath.Join(nested, "file"), strings.NewReader("abc"), client.WriteFileOptions{CreateParents: true})
	requireErrorCode(t, err, http.StatusBadRequest, "invalid_request")
	if got := namesIn(t, nested); len(got) != 0 {
		t.Errorf("interrupted upload left %q", got)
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

func TestAgentsOwnFailureReturnsTheLoggedError(t *testing.T) {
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

	_, _, err := agent.Client.StartProcess(context.Background(), client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: steps("exit:0")}, client.ProcessOptions{})
	requireErrorCode(t, err, http.StatusInternalServerError, "internal")
	found := errorsInLog(t, agent)
	if len(found) != 1 || !strings.Contains(fmt.Sprint(found[0]["error"]), processes) {
		t.Fatalf("the agent's log holds the errors %v, want one that names %s", found, processes)
	}
	response, ok := errors.AsType[*client.Error](err)
	if !ok || response.Message != found[0]["error"] {
		t.Errorf("client error = %v, want logged reason %q", err, found[0]["error"])
	}
}

// TestFullDiskUpload needs a writable directory on a disposable volume
// with less than 64 KiB free. Never fill the host volume to provoke an error.
func TestFullDiskUpload(t *testing.T) {
	covers(t, "FILE-1", "ADR 0012")
	root := os.Getenv("REMOTE_AGENT_FULL_DISK")
	if root == "" {
		t.Skip("set REMOTE_AGENT_FULL_DISK to a directory on a full test volume")
	}
	dir, err := os.MkdirTemp(root, "upload-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	agent := startAgent(t)
	path := filepath.Join(dir, "report")
	_, _, err = agent.Client.WriteFile(context.Background(), path, bytes.NewReader(make([]byte, 64<<10)), client.WriteFileOptions{})
	requireErrorCode(t, err, http.StatusInternalServerError, "disk_full")
	if left := namesIn(t, dir); len(left) != 0 {
		t.Errorf("failed upload left files %v", left)
	}
}
