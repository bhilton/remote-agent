package acceptance

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/bhilton/remote-agent/client"
)

// makeLink makes a symbolic link at link that leads to target. On Windows
// an account needs a right of its own to make one, and a case that needs a
// link is skipped where the account lacks it.
func makeLink(t *testing.T, target, link string) {
	t.Helper()
	// Windows reports a missing link privilege separately from access denied.
	const privilegeNotHeld = syscall.Errno(1314) // ERROR_PRIVILEGE_NOT_HELD
	err := os.Symlink(target, link)
	if runtime.GOOS == "windows" && (errors.Is(err, privilegeNotHeld) || errors.Is(err, fs.ErrPermission) || errors.Is(err, errors.ErrUnsupported)) {
		t.Skipf("cannot create symbolic links on Windows: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// requireLink fails the case unless path is still a symbolic link.
func requireLink(t *testing.T, path string) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&fs.ModeSymlink == 0 {
		t.Fatalf("%s is no longer a symbolic link (%v)", path, err)
	}
}

// requireFileOfItsOwn fails the case unless path itself is a regular file,
// and not a link to one, that holds the content.
func requireFileOfItsOwn(t *testing.T, path, content string) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("%s is not a regular file of its own after the upload (%v)", path, err)
	}
	requireLocal(t, path, content)
}

// linkedFile makes a directory "store" that holds the file app.conf with
// the content "old", and a directory "etc" that holds a link of the same
// name to it. The link names the file relative to its own directory.
func linkedFile(t *testing.T) (store, etc, target, link string) {
	t.Helper()
	root := t.TempDir()
	store, etc = filepath.Join(root, "store"), filepath.Join(root, "etc")
	for _, dir := range []string{store, etc} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	target, link = filepath.Join(store, "app.conf"), filepath.Join(etc, "app.conf")
	writeLocal(t, target, "old")
	makeLink(t, filepath.Join("..", "store", "app.conf"), link)
	return store, etc, target, link
}

// An upload to a path that is a symbolic link replaces the link: the path
// holds the upload as a file of its own afterwards, as it would after a
// file was moved there. The file that the link led to is not touched. It
// is the replaced file in what the answer says and in what the new file
// keeps, here the permission bits.
func TestUploadReplacesASymbolicLink(t *testing.T) {
	covers(t, "FILE-1", "ADR 0032")
	t.Parallel()
	agent := startAgent(t)
	store, etc, target, link := linkedFile(t)

	written, created := upload(t, agent, link, "new content", client.WriteFileOptions{})
	if created {
		t.Error("the agent says the file is new, although the link led to a file")
	}
	if written.Path != link || written.Type != client.FileTypeFile || written.Size != int64(len("new content")) {
		t.Errorf("the answer describes %+v, want the path of the request as a file of %d bytes", written.FileInfo, len("new content"))
	}
	// writeLocal gave the file that the link led to the mode 0600.
	if runtime.GOOS != "windows" && written.Mode != "0600" {
		t.Errorf("the new file has the mode %q, want the 0600 of the file that the link led to", written.Mode)
	}
	requireFileOfItsOwn(t, link, "new content")
	requireLocal(t, target, "old")
	if got := download(t, agent, link, 0); got != "new content" {
		t.Errorf("a read of the path returns %q, want what was uploaded to it", got)
	}
	// The upload was a rename in the directory of the path: nothing is left
	// beside the new file, and nothing was made beside the old one.
	if in := namesIn(t, etc); !slices.Equal(in, []string{"app.conf"}) {
		t.Errorf("the directory of the path holds %q, want the new file alone", in)
	}
	if in := namesIn(t, store); !slices.Equal(in, []string{"app.conf"}) {
		t.Errorf("the directory of the file that the link led to holds %q, want that file alone", in)
	}
}

// A symbolic link that leads to nothing is replaced by a new file. Nothing
// is made where the link led.
func TestUploadToALinkThatLeadsNowhereCreatesAFile(t *testing.T) {
	covers(t, "FILE-1", "ADR 0032")
	t.Parallel()
	agent := startAgent(t)
	dir := t.TempDir()
	link := filepath.Join(dir, "app.conf")
	makeLink(t, "missing.conf", link)

	written, created := upload(t, agent, link, "content", client.WriteFileOptions{})
	if !created {
		t.Error("the agent says the upload replaced a file, although the link led to nothing")
	}
	if written.Path != link || written.Type != client.FileTypeFile || written.Size != int64(len("content")) {
		t.Errorf("the answer describes %+v, want the path of the request as a file of %d bytes", written.FileInfo, len("content"))
	}
	if runtime.GOOS != "windows" && written.Mode != "0644" {
		t.Errorf("the new file has the mode %q, want the 0644 of a new file", written.Mode)
	}
	requireFileOfItsOwn(t, link, "content")
	if in := namesIn(t, dir); !slices.Equal(in, []string{"app.conf"}) {
		t.Errorf("the directory holds %q, want the new file alone", in)
	}
}

// A symbolic link that leads to a directory is refused as a directory is.
// The link stays, and nothing is written into the directory.
func TestUploadToALinkToADirectoryIsRefused(t *testing.T) {
	covers(t, "FILE-1", "ADR 0032")
	t.Parallel()
	agent := startAgent(t)
	root := t.TempDir()
	directory, link := filepath.Join(root, "directory"), filepath.Join(root, "link")
	if err := os.Mkdir(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	makeLink(t, directory, link)

	_, _, err := agent.Client.WriteFile(context.Background(), link, strings.NewReader("content"), client.WriteFileOptions{})
	requireErrorCode(t, err, http.StatusConflict, "not_a_file")
	requireLink(t, link)
	if in := namesIn(t, directory); len(in) != 0 {
		t.Errorf("the directory that the link leads to holds %q after the refused upload, want nothing", in)
	}
	if in := namesIn(t, root); !slices.Equal(in, []string{"directory", "link"}) {
		t.Errorf("the directory of the link holds %q after the refused upload, want the directory and the link", in)
	}
}
