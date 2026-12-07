package acceptance

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/bhilton/remote-agent/client"
)

// The file cases run on the machine of the agent, as every case does
// (ADR 0015). They prepare and inspect files directly, and reach the agent
// only through its API.

// writeLocal writes a file without the agent.
func writeLocal(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// appendLocal appends to a file without the agent, the way a program that
// opens its log for every line does.
func appendLocal(t *testing.T, path, content string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.WriteString(content); err != nil {
		t.Fatal(err)
	}
}

// requireLocal fails the case unless the file holds the content.
func requireLocal(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != want {
		t.Fatalf("%s holds %q (%v), want %q", path, got, err, want)
	}
}

// namesIn returns the names in a directory, in the order of the names.
func namesIn(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

// sumOf returns the SHA-256 checksum the way the API writes it.
func sumOf(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

// upload writes a file through the agent and fails the case when the agent
// refuses.
func upload(t *testing.T, agent *Agent, path, content string, opts client.WriteFileOptions) (*client.WrittenFile, bool) {
	t.Helper()
	written, created, err := agent.Client.WriteFile(context.Background(), path, bytes.NewReader([]byte(content)), opts)
	if err != nil {
		t.Fatalf("writing %s: %v", path, err)
	}
	return written, created
}

// download reads a file through the agent to its end.
func download(t *testing.T, agent *Agent, path string, offset int64) string {
	t.Helper()
	reader, err := agent.Client.ReadFile(context.Background(), path, client.ReadFileOptions{Offset: offset})
	if err != nil {
		t.Fatalf("reading %s from offset %d: %v", path, offset, err)
	}
	defer reader.Close()
	data, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("reading %s from offset %d: %v", path, offset, err)
	}
	return string(data)
}

// getWithHeader sends a GET request that the client package has no call
// for, and returns the status, the headers and the body of the answer.
func getWithHeader(t *testing.T, agent *Agent, path string, query url.Values, header http.Header) (int, http.Header, string) {
	t.Helper()
	request, err := http.NewRequest(http.MethodGet, agent.BaseURL+path+"?"+query.Encode(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, values := range header {
		request.Header[name] = values
	}
	response, err := agent.HTTP.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, response.Header, string(body)
}

// rootOf returns the root of the file system that holds path.
func rootOf(path string) string {
	return filepath.VolumeName(path) + string(filepath.Separator)
}
