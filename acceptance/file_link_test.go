package acceptance

import (
	"context"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/bhilton/remote-agent/client"
)

// requireLink fails the case unless path is still a symbolic link.
func requireLink(t *testing.T, path string) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&fs.ModeSymlink == 0 {
		t.Fatalf("%s is no longer a symbolic link (%v)", path, err)
	}
}

// An upload to a path that is a symbolic link writes the file that the link
// leads to, as a read of the path reads that file. The link stays. The file
// is replaced in one step in its own directory, and nothing else is left
// in either directory.
func TestUploadWritesThroughASymbolicLink(t *testing.T) {
	covers(t, "FILE-1", "ADR 0032")
	if runtime.GOOS == "windows" {
		t.Skip("creating a symbolic link needs a privilege on Windows")
	}
	t.Parallel()
	agent := startAgent(t)
	root := t.TempDir()
	store, etc := filepath.Join(root, "store"), filepath.Join(root, "etc")
	for _, dir := range []string{store, etc} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	target, link := filepath.Join(store, "app.conf"), filepath.Join(etc, "app.conf")
	writeLocal(t, target, "old")
	// The link names its target relative to its own directory.
	if err := os.Symlink(filepath.Join("..", "store", "app.conf"), link); err != nil {
		t.Fatal(err)
	}

	written, created := upload(t, agent, link, "new content", client.WriteFileOptions{})
	if created {
		t.Error("the agent says the file is new, although the link led to a file")
	}
	if written.Path != link || written.Type != client.FileTypeFile || written.Size != int64(len("new content")) || written.Mode != "0600" {
		t.Errorf("the answer describes %+v, want the path of the request as a file of %d bytes with the mode 0600 of the file it replaced", written.FileInfo, len("new content"))
	}
	requireLink(t, link)
	requireLocal(t, target, "new content")
	if got := download(t, agent, link, 0); got != "new content" {
		t.Errorf("a read of the link returns %q, want what was uploaded to it", got)
	}
	if in := namesIn(t, store); !slices.Equal(in, []string{"app.conf"}) {
		t.Errorf("the directory of the file holds %q, want the file alone", in)
	}
	if in := namesIn(t, etc); !slices.Equal(in, []string{"app.conf"}) {
		t.Errorf("the directory of the link holds %q, want the link alone", in)
	}
}

// A symbolic link that leads to nothing is refused. Writing through it
// would create a file at a path that the client did not name.
func TestUploadToALinkThatLeadsNowhereIsRefused(t *testing.T) {
	covers(t, "FILE-1", "ADR 0032")
	if runtime.GOOS == "windows" {
		t.Skip("creating a symbolic link needs a privilege on Windows")
	}
	t.Parallel()
	agent := startAgent(t)
	dir := t.TempDir()
	link := filepath.Join(dir, "app.conf")
	if err := os.Symlink("missing.conf", link); err != nil {
		t.Fatal(err)
	}

	_, _, err := agent.Client.WriteFile(context.Background(), link, strings.NewReader("content"), client.WriteFileOptions{})
	requireErrorCode(t, err, http.StatusConflict, "not_a_file")
	requireLink(t, link)
	if in := namesIn(t, dir); !slices.Equal(in, []string{"app.conf"}) {
		t.Errorf("the directory holds %q after the refused upload, want the link alone", in)
	}
}
