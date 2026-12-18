package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// target returns the request target for an endpoint with a path parameter
// and further parameters, given as name and value in turn.
func target(endpoint, path string, more ...string) string {
	query := url.Values{"path": {path}}
	for i := 0; i+1 < len(more); i += 2 {
		query.Add(more[i], more[i+1])
	}
	return endpoint + "?" + query.Encode()
}

func (a *testAPI) doWithHeader(method, target, header, value string) *httptest.ResponseRecorder {
	a.t.Helper()
	request := httptest.NewRequest(method, target, nil)
	request.Header.Set(header, value)
	recorder := httptest.NewRecorder()
	a.handler.ServeHTTP(recorder, request)
	return recorder
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFileContentByOffset(t *testing.T) {
	api := newTestAPI(t)
	path := filepath.Join(t.TempDir(), "data.bin")
	writeTestFile(t, path, "0123456789")
	for offset, want := range map[string]string{"": "0123456789", "0": "0123456789", "4": "456789", "10": ""} {
		at := target("/v1/files/content", path)
		if offset != "" {
			at = target("/v1/files/content", path, "offset", offset)
		}
		response := api.do(http.MethodGet, at, "")
		if response.Code != http.StatusOK || response.Body.String() != want {
			t.Errorf("offset %q: status %d with %q, want 200 with %q", offset, response.Code, response.Body, want)
		}
		if got := response.Header().Get("Content-Type"); got != "application/octet-stream" {
			t.Errorf("offset %q: Content-Type = %q", offset, got)
		}
		if got := response.Header().Get("Accept-Ranges"); got != "bytes" {
			t.Errorf("offset %q: Accept-Ranges = %q, want bytes", offset, got)
		}
	}
	response := api.do(http.MethodGet, target("/v1/files/content", path, "offset", "11"), "")
	requireError(t, "offset past the end", response, http.StatusRequestedRangeNotSatisfiable, codeOffsetOutOfRange)
}

// A download tool resumes with a Range header. It gets what the header
// asks for, in the way HTTP defines, and errors in the format of this API.
func TestFileContentByRangeHeader(t *testing.T) {
	api := newTestAPI(t)
	path := filepath.Join(t.TempDir(), "data.bin")
	writeTestFile(t, path, "0123456789")
	cases := map[string]struct {
		header       string
		status       int
		body         string
		contentRange string
	}{
		"from an offset":       {"bytes=4-", 206, "456789", "bytes 4-9/10"},
		"a closed range":       {"bytes=2-5", 206, "2345", "bytes 2-5/10"},
		"an end past the file": {"bytes=8-99", 206, "89", "bytes 8-9/10"},
		"the last bytes":       {"bytes=-3", 206, "789", "bytes 7-9/10"},
		"more than there is":   {"bytes=-99", 206, "0123456789", "bytes 0-9/10"},
		"another unit":         {"lines=1-2", 200, "0123456789", ""},
	}
	for name, tc := range cases {
		response := api.doWithHeader(http.MethodGet, target("/v1/files/content", path), "Range", tc.header)
		if response.Code != tc.status || response.Body.String() != tc.body {
			t.Errorf("%s: status %d with %q, want %d with %q", name, response.Code, response.Body, tc.status, tc.body)
		}
		if got := response.Header().Get("Content-Range"); got != tc.contentRange {
			t.Errorf("%s: Content-Range = %q, want %q", name, got, tc.contentRange)
		}
	}
	for name, header := range map[string]string{"from the end on": "bytes=10-", "past the end": "bytes=50-60", "no last bytes": "bytes=-0"} {
		response := api.doWithHeader(http.MethodGet, target("/v1/files/content", path), "Range", header)
		requireError(t, name, response, http.StatusRequestedRangeNotSatisfiable, codeOffsetOutOfRange)
		if got := response.Header().Get("Content-Range"); got != "bytes */10" {
			t.Errorf("%s: Content-Range = %q, want the size of the file", name, got)
		}
	}
	for name, header := range map[string]string{"two ranges": "bytes=0-1,4-5", "no numbers": "bytes=a-b", "backwards": "bytes=5-2", "no dash": "bytes=5"} {
		response := api.doWithHeader(http.MethodGet, target("/v1/files/content", path), "Range", header)
		requireError(t, name, response, http.StatusBadRequest, codeInvalidRequest)
	}
	for name, more := range map[string][]string{"with offset": {"offset", "2"}, "with follow": {"follow", "true"}} {
		response := api.doWithHeader(http.MethodGet, target("/v1/files/content", path, more...), "Range", "bytes=1-")
		requireError(t, name, response, http.StatusBadRequest, codeInvalidRequest)
	}
}

func TestFileRequestsThatAreRefused(t *testing.T) {
	api := newTestAPI(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	writeTestFile(t, file, "x")
	missing := filepath.Join(dir, "missing")
	full := filepath.Join(dir, "full")
	if err := os.Mkdir(full, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(full, "inside"), "x")
	cases := map[string]struct {
		method, target string
		status         int
		code           string
	}{
		"no path":                 {http.MethodGet, "/v1/files/stat", 400, codeInvalidRequest},
		"relative path":           {http.MethodGet, target("/v1/files/stat", "relative/file"), 400, codeInvalidRequest},
		"path given twice":        {http.MethodGet, target("/v1/files/stat", file, "path", file), 400, codeInvalidRequest},
		"unknown parameter":       {http.MethodGet, target("/v1/files/stat", file, "follow", "true"), 400, codeInvalidRequest},
		"stat of nothing":         {http.MethodGet, target("/v1/files/stat", missing), 404, codeFileNotFound},
		"content of nothing":      {http.MethodGet, target("/v1/files/content", missing), 404, codeFileNotFound},
		"content of a directory":  {http.MethodGet, target("/v1/files/content", dir), 409, codeNotAFile},
		"checksum of a directory": {http.MethodGet, target("/v1/files/checksum", dir), 409, codeNotAFile},
		"list of a file":          {http.MethodGet, target("/v1/files/list", file), 409, codeNotADirectory},
		"list of nothing":         {http.MethodGet, target("/v1/files/list", missing), 404, codeFileNotFound},
		"archive of a file":       {http.MethodGet, target("/v1/files/archive", file), 409, codeNotADirectory},
		"mkdir over a file":       {http.MethodPost, target("/v1/files/mkdir", file), 409, codeNotADirectory},
		"delete of nothing":       {http.MethodDelete, target("/v1/files", missing), 404, codeFileNotFound},
		"delete of a full folder": {http.MethodDelete, target("/v1/files", full), 409, codeDirectoryNotEmpty},
		"empty parent flag":       {http.MethodPut, target("/v1/files/content", file, "create_parents", ""), 400, codeInvalidRequest},
		"upload over a directory": {http.MethodPut, target("/v1/files/content", dir), 409, codeNotAFile},
		"upload into nothing":     {http.MethodPut, target("/v1/files/content", filepath.Join(missing, "file")), 404, codeFileNotFound},
		"upload, mode not octal":  {http.MethodPut, target("/v1/files/content", file, "mode", "888"), 400, codeInvalidRequest},
		"upload, mode with more":  {http.MethodPut, target("/v1/files/content", file, "mode", "4755"), 400, codeInvalidRequest},
		"follow without a path":   {http.MethodGet, "/v1/follow", 400, codeInvalidRequest},
		"follow a relative path":  {http.MethodGet, target("/v1/follow", "app.log"), 400, codeInvalidRequest},
		"follow, broken cursor":   {http.MethodGet, target("/v1/follow", file, "cursor", "!"), 400, codeInvalidCursor},
		"follow, cursor twice":    {http.MethodGet, target("/v1/follow", file, "cursor", "a", "cursor", "b"), 400, codeInvalidRequest},
	}
	for name, tc := range cases {
		body := ""
		if tc.method == http.MethodPut {
			body = "content"
		}
		requireError(t, name, api.do(tc.method, tc.target, body), tc.status, tc.code)
	}
	if content, _ := os.ReadFile(file); string(content) != "x" {
		t.Errorf("after the refused uploads the file holds %q, want it unchanged", content)
	}
}

func TestUploadParentOptions(t *testing.T) {
	api := newTestAPI(t)
	dir := filepath.Join(t.TempDir(), "missing")
	path := filepath.Join(dir, "file")
	put := func(options ...string) *httptest.ResponseRecorder {
		return api.do(http.MethodPut, target("/v1/files/content", path, options...), "data")
	}
	requireError(t, "disabled", put("create_parents", "false"), 404, codeFileNotFound)
	requireError(t, "bad flag", put("create_parents", "yes"), 400, codeInvalidRequest)
	requireError(t, "repeated flag", put("create_parents", "true", "create_parents", "true"), 400, codeInvalidRequest)
	requireError(t, "bad mode", put("create_parents", "true", "mode", "888"), 400, codeInvalidRequest)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("refused requests must leave the parent absent, got %v", err)
	}

	response := put("create_parents", "true", "mode", "0000")
	if response.Code != http.StatusCreated {
		t.Fatalf("upload with explicit zero mode: %d %s", response.Code, response.Body)
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0 {
			t.Errorf("explicit zero mode: %v (%v)", info, err)
		}
	}
}

func TestUploadStatAndChecksum(t *testing.T) {
	api := newTestAPI(t)
	path := filepath.Join(t.TempDir(), "note.txt")
	const sumOfHello = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"

	response := api.do(http.MethodPut, target("/v1/files/content", path), "hello")
	var written writtenBody
	if err := json.Unmarshal(response.Body.Bytes(), &written); err != nil || response.Code != http.StatusCreated {
		t.Fatalf("the first upload: status %d, body %s (%v)", response.Code, response.Body, err)
	}
	if written.Path != path || written.Type != "file" || written.Size != 5 || written.SHA256 != sumOfHello {
		t.Errorf("the first upload reports %+v", written)
	}
	if response = api.do(http.MethodPut, target("/v1/files/content", path), "hello"); response.Code != http.StatusOK {
		t.Errorf("the second upload: status %d, want 200 for a replaced file", response.Code)
	}

	response = api.do(http.MethodGet, target("/v1/files/checksum", path), "")
	if want := `{"path":` + quoted(path) + `,"size":5,"sha256":"` + sumOfHello + `"}`; strings.TrimSpace(response.Body.String()) != want {
		t.Errorf("checksum: %s, want %s", response.Body, want)
	}
	var stat fileBody
	response = api.do(http.MethodGet, target("/v1/files/stat", path), "")
	if err := json.Unmarshal(response.Body.Bytes(), &stat); err != nil || stat.Size != 5 || stat.Type != "file" || stat.ModifiedAt.IsZero() {
		t.Errorf("stat: %s (%v)", response.Body, err)
	}
}

func quoted(text string) string {
	encoded, _ := json.Marshal(text)
	return string(encoded)
}

func TestDirectoryOptions(t *testing.T) {
	api := newTestAPI(t)
	root := t.TempDir()
	at := target("/v1/files/mkdir", filepath.Join(root, "parent", "leaf"))
	body := `{"exclusive":true}`
	atLimit := body + strings.Repeat(" ", 1024-len(body))
	for name, invalid := range map[string]string{
		"null object":    "null",
		"null option":    `{"exclusive":null}`,
		"wrong case":     `{"EXCLUSIVE":false}`,
		"unsupported":    `{"exclusive":false,"clean":false}`,
		"wrong type":     `{"exclusive":1}`,
		"malformed":      `{"exclusive":`,
		"whitespace":     " ",
		"trailing value": body + "{}",
		"too large":      atLimit + " ",
	} {
		requireError(t, name, api.do(http.MethodPost, at, invalid), http.StatusBadRequest, codeInvalidRequest)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("after invalid requests, root contains %v (%v)", entries, err)
	}
	if response := api.do(http.MethodPost, at, atLimit); response.Code != http.StatusCreated {
		t.Fatalf("at limit: status %d, body %s", response.Code, response.Body)
	}
	requireError(t, "occupied", api.do(http.MethodPost, at, body), http.StatusConflict, "already_exists")
}

func TestMakeListAndDelete(t *testing.T) {
	api := newTestAPI(t)
	root := filepath.Join(t.TempDir(), "a")
	deep := filepath.Join(root, "b", "c")
	if response := api.do(http.MethodPost, target("/v1/files/mkdir", deep), ""); response.Code != http.StatusCreated {
		t.Fatalf("mkdir: status %d, body %s", response.Code, response.Body)
	}
	if response := api.do(http.MethodPost, target("/v1/files/mkdir", deep), "{}"); response.Code != http.StatusOK {
		t.Errorf("a second mkdir: status %d, want 200", response.Code)
	}
	requireError(t, "mkdir with a body", api.do(http.MethodPost, target("/v1/files/mkdir", deep), `{"mode":"0700"}`), 400, codeInvalidRequest)
	writeTestFile(t, filepath.Join(deep, "file.txt"), "x")

	var list struct {
		Entries []fileBody `json:"entries"`
	}
	response := api.do(http.MethodGet, target("/v1/files/list", root, "recursive", "true"), "")
	if err := json.Unmarshal(response.Body.Bytes(), &list); err != nil || response.Code != http.StatusOK {
		t.Fatalf("list: status %d, body %s (%v)", response.Code, response.Body, err)
	}
	var got []string
	for _, entry := range list.Entries {
		got = append(got, entry.Type+" "+strings.TrimPrefix(filepath.ToSlash(entry.Path), filepath.ToSlash(root)))
	}
	if want := "directory /b|directory /b/c|file /b/c/file.txt"; strings.Join(got, "|") != want {
		t.Errorf("list: %q, want %q", strings.Join(got, "|"), want)
	}
	empty := filepath.Join(root, "b", "empty")
	if response := api.do(http.MethodPost, target("/v1/files/mkdir", empty), ""); response.Code != http.StatusCreated {
		t.Fatalf("mkdir: status %d, body %s", response.Code, response.Body)
	}
	response = api.do(http.MethodGet, target("/v1/files/list", empty), "")
	if strings.TrimSpace(response.Body.String()) != `{"entries":[]}` {
		t.Errorf("a list with nothing in it: %s, want an empty list", response.Body)
	}

	if response := api.do(http.MethodDelete, target("/v1/files", root, "recursive", "true"), ""); response.Code != http.StatusNoContent {
		t.Errorf("delete: status %d, body %s", response.Code, response.Body)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Errorf("the tree is still there after its removal (%v)", err)
	}
}

// readFrames reads a follow response: each line as its JSON object, with
// the bytes of a data frame under "data".
func readFrames(t *testing.T, body io.Reader) []map[string]any {
	t.Helper()
	var frames []map[string]any
	reader := bufio.NewReader(body)
	for {
		line, err := reader.ReadBytes('\n')
		if err == io.EOF && len(line) == 0 {
			return frames
		}
		if err != nil {
			t.Fatalf("reading a frame: %v", err)
		}
		var frame map[string]any
		if err := json.Unmarshal(line, &frame); err != nil {
			t.Fatalf("the line %q is not a frame: %v", line, err)
		}
		if length, ok := frame["len"].(float64); ok {
			data := make([]byte, int(length))
			if _, err := io.ReadFull(reader, data); err != nil {
				t.Fatalf("reading the bytes of a frame: %v", err)
			}
			frame["data"] = string(data)
		}
		frames = append(frames, frame)
	}
}

// A follow that is asked to deliver once is a complete response: the
// events of everything that is there, with a cursor last.
func TestFollowOnce(t *testing.T) {
	api := newTestAPI(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	// Bytes that are no text and a line feed, to show that data is not
	// taken for frames.
	content := "one\n{\"event\":\"fake\"}\n\x00\xff"
	writeTestFile(t, path, content)

	response := api.do(http.MethodGet, target("/v1/follow", filepath.Join(dir, "*.log"), "once", "true"), "")
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != followContentType {
		t.Fatalf("status %d, Content-Type %q", response.Code, response.Header().Get("Content-Type"))
	}
	frames := readFrames(t, bytes.NewReader(response.Body.Bytes()))
	if len(frames) != 3 {
		t.Fatalf("got %d frames, want found, data and cursor: %v", len(frames), frames)
	}
	if found := frames[0]; found["event"] != "found" || found["file"] != 1.0 || found["path"] != path || found["offset"] != 0.0 {
		t.Errorf("the first frame is %v, want the file found at offset 0", found)
	}
	if data := frames[1]; data["event"] != "data" || data["file"] != 1.0 || data["offset"] != 0.0 || data["data"] != content {
		t.Errorf("the second frame is %v, want the content", data)
	}
	cursor, _ := frames[2]["cursor"].(string)
	if frames[2]["event"] != "cursor" || cursor == "" {
		t.Fatalf("the last frame is %v, want a cursor", frames[2])
	}

	response = api.do(http.MethodGet, target("/v1/follow", filepath.Join(dir, "*.log"), "once", "true", "cursor", cursor), "")
	frames = readFrames(t, bytes.NewReader(response.Body.Bytes()))
	if len(frames) != 2 || frames[0]["event"] != "found" || frames[0]["offset"] != float64(len(content)) || frames[1]["event"] != "cursor" {
		t.Errorf("from the cursor on came %v, want the file found at its end and a cursor", frames)
	}
}

// A chunked request can have no body without declaring its length.
func TestDirectoryEmptyChunkedRequest(t *testing.T) {
	api := newTestAPI(t)
	at := target("/v1/files/mkdir", t.TempDir())
	request := httptest.NewRequest(http.MethodPost, at, io.NopCloser(strings.NewReader("")))
	recorder := httptest.NewRecorder()
	api.handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Errorf("empty request: status %d, body %s", recorder.Code, recorder.Body)
	}
}
