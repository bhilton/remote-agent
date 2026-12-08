package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// cutShort is the body of a request whose client sent less than it
// announced. net/http hands a handler exactly this error then.
type cutShort struct {
	sent io.Reader
}

func (c *cutShort) Read(buffer []byte) (int, error) {
	n, err := c.sent.Read(buffer)
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

// An upload that ends before all of it arrived is the client's failure, or
// the network's. It is not answered as the agent's, and it does not fill the
// agent's log with errors that nobody operating the agent can act on.
func TestUploadThatIsCutShortIsNotTheAgentsFailure(t *testing.T) {
	api := newTestAPI(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "data.bin")
	writeTestFile(t, path, "before")

	request := httptest.NewRequest(http.MethodPut, target("/v1/files/content", path), &cutShort{sent: strings.NewReader("abc")})
	recorder := httptest.NewRecorder()
	api.handler.ServeHTTP(recorder, request)

	requireError(t, "upload cut short", recorder, http.StatusBadRequest, codeInvalidRequest)
	if api.log.Len() != 0 {
		t.Errorf("the agent's log holds %q, want nothing", api.log)
	}
	if content, err := os.ReadFile(path); err != nil || string(content) != "before" {
		t.Errorf("the file holds %q (%v), want it unchanged", content, err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Errorf("the directory holds %d entries (%v), want only the file", len(entries), err)
	}
}

// What the agent says about a failure of its own does not show where its
// files are: the message would otherwise carry paths inside the state
// location to every client. The reason is in the agent's log.
func TestAgentsOwnFailureDoesNotShowItsFiles(t *testing.T) {
	api := newTestAPI(t)
	// A file where the directory of the processes belongs: no process can be
	// recorded, and the operating system's error names the path.
	if err := os.RemoveAll(api.root); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, api.root, "in the way")

	response := api.do(http.MethodPost, "/v1/processes", `{"argv":["true"]}`)
	message := requireError(t, "start", response, http.StatusInternalServerError, codeInternal)
	if strings.Contains(message, filepath.Base(api.root)) || strings.Contains(response.Body.String(), filepath.Dir(api.root)) {
		t.Errorf("the message %q shows the agent's files", message)
	}
	if !strings.Contains(api.log.String(), filepath.Base(api.root)) || !strings.Contains(api.log.String(), `"level":"ERROR"`) {
		t.Errorf("the log %q does not hold the failure with its path", api.log)
	}
}

// refusedName returns a file name that no file system of this operating
// system holds: one with a character Windows reserves, and elsewhere one
// longer than a name may be.
func refusedName() string {
	if runtime.GOOS == "windows" {
		return "a|b"
	}
	return strings.Repeat("n", 300)
}

// A name that the file system cannot hold is wrong whatever is on disk, so
// it is refused as a request and not reported as the agent's failure.
func TestNameTheFileSystemRefusesIsAnInvalidRequest(t *testing.T) {
	api := newTestAPI(t)
	path := filepath.Join(t.TempDir(), refusedName())
	for name, response := range map[string]*httptest.ResponseRecorder{
		"stat":   api.do(http.MethodGet, target("/v1/files/stat", path), ""),
		"read":   api.do(http.MethodGet, target("/v1/files/content", path), ""),
		"upload": api.do(http.MethodPut, target("/v1/files/content", path), "abc"),
	} {
		requireError(t, name, response, http.StatusBadRequest, codeInvalidRequest)
	}
	if api.log.Len() != 0 {
		t.Errorf("the agent's log holds %q, want nothing", api.log)
	}
}
