package acceptance

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// A failed lookup must never look like a successful query of a full disk.
func TestFilesystemSpaceErrors(t *testing.T) {
	covers(t, "OPS-8", "ADR 0032", "ADR 0050")
	t.Parallel()
	agent := startAgent(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	writeLocal(t, file, "content")
	ctx := caseContext(t)
	_, err := agent.Client.FilesystemSpace(ctx, file)
	requireErrorCode(t, err, http.StatusConflict, "not_a_directory")
	_, err = agent.Client.FilesystemSpace(ctx, filepath.Join(dir, "missing"))
	requireErrorCode(t, err, http.StatusNotFound, "file_not_found")
	_, err = agent.Client.FilesystemSpace(ctx, "relative")
	requireErrorCode(t, err, http.StatusBadRequest, "invalid_request")
	path := "path=" + url.QueryEscape(dir)
	for _, query := range []string{"", path + "&" + path, path + "&extra=1"} {
		if status, code := sendRaw(t, agent, http.MethodGet, "/v1/files/space?"+query, ""); status != http.StatusBadRequest || code != "invalid_request" {
			t.Errorf("query %q returned %d %q, want 400 invalid_request", query, status, code)
		}
	}
	t.Run("inaccessible", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("requires Unix directory search permissions enforced for this account")
		}
		parent := t.TempDir()
		child := filepath.Join(parent, "child")
		if err := os.Mkdir(child, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(parent, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := os.Chmod(parent, 0700); err != nil {
				t.Error(err)
			}
		})
		_, err := agent.Client.FilesystemSpace(caseContext(t), child)
		requireErrorCode(t, err, http.StatusForbidden, "permission_denied")
	})
}

func TestFilesystemSpace(t *testing.T) {
	covers(t, "OPS-8", "ADR 0032", "ADR 0050")
	t.Parallel()
	bothModes(t, func(t *testing.T, mode agentMode) {
		agent := mode.start(t)
		dir := filepath.Join(t.TempDir(), "workspace & +")
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		checkFilesystemSpace(t, agent, dir)
		t.Run("link", func(t *testing.T) {
			link := filepath.Join(t.TempDir(), "link")
			makeLink(t, dir, link)
			checkFilesystemSpace(t, agent, link)
		})
	})
}

// Other writers can change the free count during the request. Take a
// fresh sample if the result falls outside the surrounding observations.
func checkFilesystemSpace(t *testing.T, agent *Agent, dir string) {
	t.Helper()
	const attempts = 5
	for attempt := range attempts {
		total, before := localSpace(t, dir)
		space, err := agent.Client.FilesystemSpace(caseContext(t), dir)
		if err != nil {
			t.Fatal(err)
		}
		_, after := localSpace(t, dir)
		if space.TotalBytes != total {
			t.Fatalf("total bytes = %d, OS reports %d", space.TotalBytes, total)
		}
		if space.AvailableBytes >= min(before, after) && space.AvailableBytes <= max(before, after) {
			return
		}
		if attempt == attempts-1 {
			t.Fatalf("available bytes = %d, OS reported %d before and %d after", space.AvailableBytes, before, after)
		}
	}
}
