package files

import (
	"errors"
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

// requireRegular fails the test unless path is a regular file of its own,
// not a link to one.
func requireRegular(t *testing.T, path string) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("%s is not a regular file of its own (%v, %v)", path, info, err)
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

// An upload to a link replaces the link with the new file, and the file
// the link led to keeps its content (ADR 0032). The new file takes the
// permission bits of the file the link led to, as of any file it replaces.
func TestWriteReplacesASymbolicLink(t *testing.T) {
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
				t.Errorf("the file has the mode %s, want the 0600 of the file the link led to", written.Info.Mode)
			}
			requireRegular(t, link)
			requireContent(t, link, "new content")
			requireContent(t, target, "old")
			if middle := filepath.Join(etc, "middle"); slices.Contains(before, "middle") {
				requireLink(t, middle)
			}
			if got := names(t, store); !slices.Equal(got, []string{"app.conf"}) {
				t.Errorf("the directory of the old file holds %v, want the file alone", got)
			}
			if got := names(t, etc); !slices.Equal(got, before) {
				t.Errorf("the directory of the path holds %v, want %v", got, before)
			}
		})
	}
}

func TestWriteOverASymbolicLinkSetsTheModeOfTheNewFileOnly(t *testing.T) {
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
	requireRegular(t, link)
	if info, err := os.Lstat(link); err != nil || info.Mode().Perm() != executable {
		t.Errorf("the path holds %v (%v), want the mode %v", info, err, executable)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("the file the link led to has the mode %v, want its own 0600", info.Mode().Perm())
	}
}

// A link that leads to nothing is nothing to replace: the upload makes a
// new file at the path, and nothing where the link led.
func TestWriteOverALinkThatLeadsNowhereCreatesAFile(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "app.conf")
	symlink(t, "missing.conf", link)
	written, err := Write(link, strings.NewReader("content"), WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !written.Created || written.Info.Path != link || written.Info.Type != TypeFile {
		t.Errorf("Write reports %+v, want a created file described by the path given", written)
	}
	if runtime.GOOS != "windows" && written.Info.Mode != "0644" {
		t.Errorf("the file has the mode %s, want the default 0644", written.Info.Mode)
	}
	requireRegular(t, link)
	requireContent(t, link, "content")
	if _, err := os.Lstat(filepath.Join(dir, "missing.conf")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("something was made where the link led (%v)", err)
	}
	if got := names(t, dir); !slices.Equal(got, []string{"app.conf"}) {
		t.Errorf("the directory holds %v, want the new file alone", got)
	}
}

func TestWriteRefusesALinkToADirectory(t *testing.T) {
	dir := t.TempDir()
	target := t.TempDir()
	link := filepath.Join(dir, "link")
	symlink(t, target, link)
	if _, err := Write(link, strings.NewReader("content"), WriteOptions{}); KindOf(err) != KindNotAFile {
		t.Errorf("got %v, want ErrNotAFile", err)
	}
	requireLink(t, link)
	if got := names(t, target); len(got) != 0 {
		t.Errorf("the directory the link leads to holds %v, want nothing", got)
	}
	if got := names(t, dir); !slices.Equal(got, []string{"link"}) {
		t.Errorf("the directory of the link holds %v, want the link alone", got)
	}
}

// A failed upload to a link leaves the link a link and the file it led to
// as it was, and the temporary file, which is in the directory of the
// path, is gone.
func TestWriteOverALinkThatFailsChangesNothing(t *testing.T) {
	store, etc, target := linkedFile(t, "old")
	link := filepath.Join(etc, "app.conf")
	symlink(t, target, link)
	if _, err := Write(link, &failingReader{}, WriteOptions{}); !errors.Is(err, errConnectionBroke) {
		t.Fatalf("write returned %v, want the error of the reader", err)
	}
	requireLink(t, link)
	requireContent(t, target, "old")
	if got := names(t, etc); !slices.Equal(got, []string{"app.conf"}) {
		t.Errorf("the directory of the path holds %v, want the link alone", got)
	}
	if got := names(t, store); !slices.Equal(got, []string{"app.conf"}) {
		t.Errorf("the directory of the old file holds %v, want the file alone", got)
	}
}

func TestWriteAvoidsDanglingLinkTarget(t *testing.T) {
	for _, shape := range []string{"relative", "absolute", "chain", "parent after symlink"} {
		t.Run(shape, func(t *testing.T) {
			dir := t.TempDir()
			link := filepath.Join(dir, "link")
			missing := uploadExample("0")
			target := missing
			switch shape {
			case "absolute":
				target = filepath.Join(dir, missing)
			case "chain":
				symlink(t, filepath.Join(dir, missing), filepath.Join(dir, "middle"))
				target = "middle"
			case "parent after symlink":
				if runtime.GOOS == "windows" {
					t.Skip("Unix resolves .. after following the symlink")
				}
				if err := os.MkdirAll(filepath.Join(dir, "nested", "child"), 0755); err != nil {
					t.Fatal(err)
				}
				symlink(t, "nested/child", filepath.Join(dir, "alias"))
				symlink(t, "../"+missing, filepath.Join(dir, "nested", "middle"))
				// Cleaning the path first would look for middle in dir and miss the link.
				target = "alias/../middle"
			}
			symlink(t, target, link)
			before := names(t, dir)
			body := &failingReader{duringUpload: func() {
				if _, err := os.Stat(link); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("destination during upload: %v, want no file", err)
				}
				got := names(t, dir)
				if len(got) != len(before)+1 || !isUpload(got[0], "1") {
					t.Errorf("during upload got %q, want temporary file with digit 1 alongside %q", got, before)
				}
			}}
			if _, err := Write(link, body, WriteOptions{}); !errors.Is(err, errConnectionBroke) {
				t.Fatalf("write returned %v, want the error of the reader", err)
			}
			requireLink(t, link)
			if got := names(t, dir); !slices.Equal(got, before) {
				t.Errorf("after failed write got %q, want %q", got, before)
			}
		})
	}
}
