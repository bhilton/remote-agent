package files

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"testing"
)

// archived returns the entries of an archive as "name=content" for files,
// "name/" for directories and "name->target" for links.
func archived(t *testing.T, data []byte) []string {
	t.Helper()
	var entries []string
	reader := tar.NewReader(bytes.NewReader(data))
	for {
		entry, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return entries
		}
		if err != nil {
			t.Fatalf("the archive cannot be read: %v", err)
		}
		switch entry.Typeflag {
		case tar.TypeDir:
			entries = append(entries, entry.Name)
		case tar.TypeSymlink:
			entries = append(entries, entry.Name+"->"+entry.Linkname)
		default:
			content, err := io.ReadAll(reader)
			if err != nil {
				t.Fatal(err)
			}
			entries = append(entries, entry.Name+"="+string(content))
		}
	}
}

func archiveOf(t *testing.T, root string) []string {
	t.Helper()
	archive, err := OpenArchive(root, ArchiveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var data bytes.Buffer
	if err := archive.WriteTo(context.Background(), &data); err != nil {
		t.Fatal(err)
	}
	return archived(t, data.Bytes())
}

func TestArchiveHoldsTheTree(t *testing.T) {
	want := []string{
		"empty/", "logs/", "logs/app.log=line 1\nline 2\n", "logs/old/",
		"logs/old/app.log.1=old line\n", "logs/old/notes.txt=", "readme.txt=read me",
	}
	if got := archiveOf(t, tree(t)); !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestArchiveStoresLinksAsLinks(t *testing.T) {
	root := tree(t)
	symlink(t, "readme.txt", filepath.Join(root, "empty", "link"))
	if got := archiveOf(t, filepath.Join(root, "empty")); !slices.Equal(got, []string{"link->readme.txt"}) {
		t.Errorf("got %q, want the link", got)
	}
}

func TestArchiveRefusesWhatIsNotADirectory(t *testing.T) {
	root := tree(t)
	if _, err := OpenArchive(filepath.Join(root, "readme.txt"), ArchiveOptions{}); KindOf(err) != KindNotADirectory {
		t.Errorf("archiving a file: got %v, want ErrNotADirectory", err)
	}
}

func TestArchiveStopsForAClientThatIsGone(t *testing.T) {
	archive, err := OpenArchive(tree(t), ArchiveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := archive.WriteTo(cancelled, io.Discard); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v, want the archive to stop", err)
	}
}
