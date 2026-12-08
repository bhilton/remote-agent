package files

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// linkedFile makes a directory "store" holding the file app.conf with the
// content and the mode 0600, and a directory "etc" for a link to it. It
// returns the two directories and the path of the file.
func linkedFile(t *testing.T, content string) (store, etc, target string) {
	t.Helper()
	root := t.TempDir()
	store, etc = filepath.Join(root, "store"), filepath.Join(root, "etc")
	for _, dir := range []string{store, etc} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	target = filepath.Join(store, "app.conf")
	writeFile(t, target, content)
	if err := os.Chmod(target, 0o600); err != nil {
		t.Fatal(err)
	}
	return store, etc, target
}

// requireLink fails the test unless path is still a symbolic link.
func requireLink(t *testing.T, path string) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&fs.ModeSymlink == 0 {
		t.Fatalf("%s is no longer a symbolic link (%v)", path, err)
	}
}

// requireContent fails the test unless the file at path holds content.
func requireContent(t *testing.T, path, content string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != content {
		t.Fatalf("%s holds %q (%v), want %q", path, got, err, content)
	}
}

// An upload to a link writes the file the link leads to, in that file's
// own directory, and leaves the link a link. Renaming over the link would
// replace it and leave the file with its old content.
func TestWriteThroughASymbolicLink(t *testing.T) {
	for _, shape := range []struct {
		name string
		// links makes the link at link, which leads to target, possibly
		// through other links in etc.
		links func(t *testing.T, target, etc, link string)
	}{
		{"relative target in another directory", func(t *testing.T, _, _, link string) {
			symlink(t, filepath.Join("..", "store", "app.conf"), link)
		}},
		{"absolute target", func(t *testing.T, target, _, link string) {
			symlink(t, target, link)
		}},
		{"chain of two links", func(t *testing.T, _, etc, link string) {
			symlink(t, filepath.Join("..", "store", "app.conf"), filepath.Join(etc, "middle"))
			symlink(t, "middle", link)
		}},
	} {
		t.Run(shape.name, func(t *testing.T) {
			store, etc, target := linkedFile(t, "old")
			link := filepath.Join(etc, "app.conf")
			shape.links(t, target, etc, link)
			before := names(t, etc)

			written, err := Write(link, strings.NewReader("new content"), WriteOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if written.Created || written.Info.Path != link || written.Info.Type != TypeFile || written.Info.Size != int64(len("new content")) {
				t.Errorf("Write reports %+v, want a replaced file described by the path given", written)
			}
			if runtime.GOOS != "windows" && written.Info.Mode != "0600" {
				t.Errorf("the file has the mode %s, want the 0600 of the file it replaced", written.Info.Mode)
			}
			requireLink(t, link)
			requireContent(t, target, "new content")
			if got := names(t, store); !slices.Equal(got, []string{"app.conf"}) {
				t.Errorf("the directory of the file holds %v, want the file alone", got)
			}
			if got := names(t, etc); !slices.Equal(got, before) {
				t.Errorf("the directory of the link holds %v, want %v", got, before)
			}
		})
	}
}

func TestWriteThroughASymbolicLinkSetsTheModeOfTheFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no permission bits")
	}
	_, etc, target := linkedFile(t, "old")
	link := filepath.Join(etc, "run.sh")
	symlink(t, target, link)
	executable := fs.FileMode(0o750)
	if _, err := Write(link, strings.NewReader("#!/bin/sh\n"), WriteOptions{Mode: &executable}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(target)
	if err != nil || info.Mode().Perm() != executable {
		t.Errorf("the file has the mode %v (%v), want %v", info.Mode().Perm(), err, executable)
	}
}

// Writing through a link that leads to nothing would create a file at a
// path that the request does not hold.
func TestWriteRefusesALinkThatLeadsNowhere(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "app.conf")
	symlink(t, "missing.conf", link)
	_, err := Write(link, strings.NewReader("content"), WriteOptions{})
	if KindOf(err) != KindNotAFile {
		t.Errorf("got %v, want ErrNotAFile", err)
	}
	requireLink(t, link)
	if got := names(t, dir); !slices.Equal(got, []string{"app.conf"}) {
		t.Errorf("the directory holds %v, want the link alone", got)
	}
}

func TestWriteRefusesALinkToADirectory(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "link")
	symlink(t, t.TempDir(), link)
	if _, err := Write(link, strings.NewReader("content"), WriteOptions{}); KindOf(err) != KindNotAFile {
		t.Errorf("got %v, want ErrNotAFile", err)
	}
	requireLink(t, link)
}

// A failed upload through a link leaves the file as it was, and the
// temporary file, which is in the directory of the file, is gone.
func TestWriteThroughALinkThatFailsChangesNothing(t *testing.T) {
	store, etc, target := linkedFile(t, "old")
	link := filepath.Join(etc, "app.conf")
	symlink(t, target, link)
	_, err := Write(link, strings.NewReader("new"), WriteOptions{SHA256: sumOf("something else")})
	if KindOf(err) != KindChecksum {
		t.Fatalf("got %v, want a checksum error", err)
	}
	requireLink(t, link)
	requireContent(t, target, "old")
	if got := names(t, store); !slices.Equal(got, []string{"app.conf"}) {
		t.Errorf("the directory of the file holds %v, want the file alone", got)
	}
}
