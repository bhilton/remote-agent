package acceptance

import (
	"archive/tar"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/bhilton/remote-agent/client"
)

// buildTree creates the tree that the directory cases work on, through the
// agent, and returns its root:
//
//	tree/
//	  b.log        "b"
//	  a.txt        "aa"
//	  logs/
//	    run.log    "run"
//	    old/
//	      x.log    ""
//	  empty/
func buildTree(t *testing.T, agent *Agent) string {
	t.Helper()
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "tree")
	// One request creates the directory and every missing one above it.
	info, created, err := agent.Client.MakeDirectory(ctx, filepath.Join(root, "logs", "old"))
	if err != nil || !created || info.Type != client.FileTypeDirectory || info.Path != filepath.Join(root, "logs", "old") {
		t.Fatalf("creating directories answered %+v (created: %v, %v)", info, created, err)
	}
	if _, created, err := agent.Client.MakeDirectory(ctx, filepath.Join(root, "logs")); err != nil || created {
		t.Fatalf("creating a directory that is there: created %v (%v), want it reported as there", created, err)
	}
	if _, _, err := agent.Client.MakeDirectory(ctx, filepath.Join(root, "empty")); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"b.log": "b", "a.txt": "aa", "logs/run.log": "run", "logs/old/x.log": ""} {
		upload(t, agent, filepath.Join(root, filepath.FromSlash(name)), content, client.WriteFileOptions{})
	}
	return root
}

// describe turns a listing into lines of type, path below root and size.
func describe(t *testing.T, root string, entries []client.FileInfo) []string {
	t.Helper()
	lines := make([]string, 0, len(entries))
	for _, entry := range entries {
		relative, err := filepath.Rel(root, entry.Path)
		if err != nil {
			t.Fatalf("the listing holds %q, which is not below %s", entry.Path, root)
		}
		if entry.ModifiedAt.IsZero() || entry.Error != "" {
			t.Errorf("entry %+v: want a time and no problem", entry)
		}
		lines = append(lines, entry.Type+" "+filepath.ToSlash(relative)+" "+strconv.FormatInt(entry.Size, 10))
	}
	return lines
}

// A directory is listed with what a client needs to pull it: a directory
// before what is in it, and the entries of a directory in the order of
// their names on every operating system.
func TestDirectoryIsListed(t *testing.T) {
	covers(t, "FILE-3", "ADR 0032")
	t.Parallel()
	agent := startAgent(t)
	root := buildTree(t, agent)
	cases := map[string]struct {
		opts client.ListFilesOptions
		want []string
	}{
		"one level": {client.ListFilesOptions{},
			[]string{"file a.txt 2", "file b.log 1", "directory empty 0", "directory logs 0"}},
		"every level": {client.ListFilesOptions{Recursive: true},
			[]string{"file a.txt 2", "file b.log 1", "directory empty 0", "directory logs 0", "directory logs/old 0", "file logs/old/x.log 0", "file logs/run.log 3"}},
		"by pattern":              {client.ListFilesOptions{Glob: "*.log"}, []string{"file b.log 1"}},
		"by pattern, every level": {client.ListFilesOptions{Recursive: true, Glob: "*.log"}, []string{"file b.log 1", "file logs/old/x.log 0", "file logs/run.log 3"}},
		"nothing matches":         {client.ListFilesOptions{Recursive: true, Glob: "*.core"}, []string{}},
	}
	for name, tc := range cases {
		entries, err := agent.Client.ListFiles(context.Background(), root, tc.opts)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if got := describe(t, root, entries); !slices.Equal(got, tc.want) {
			t.Errorf("%s:\n got %q\nwant %q", name, got, tc.want)
		}
	}
	entries, err := agent.Client.ListFiles(context.Background(), filepath.Join(root, "empty"), client.ListFilesOptions{Recursive: true})
	if err != nil || entries == nil || len(entries) != 0 {
		t.Errorf("an empty directory lists as %v (%v), want an empty list", entries, err)
	}
}

// A listing reports a symbolic link and does not follow it, so it ends on a
// tree that links to itself. Stat follows the link.
func TestListingReportsSymbolicLinks(t *testing.T) {
	covers(t, "FILE-3", "ADR 0032")
	if runtime.GOOS == "windows" {
		t.Skip("creating a symbolic link needs a privilege on Windows")
	}
	t.Parallel()
	agent := startAgent(t)
	root := buildTree(t, agent)
	if err := os.Symlink(root, filepath.Join(root, "logs", "loop")); err != nil {
		t.Fatal(err)
	}
	entries, err := agent.Client.ListFiles(context.Background(), filepath.Join(root, "logs"), client.ListFilesOptions{Recursive: true})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"symlink loop 0", "directory old 0", "file old/x.log 0", "file run.log 3"}
	if got := describe(t, filepath.Join(root, "logs"), entries); !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
	info, err := agent.Client.StatFile(context.Background(), filepath.Join(root, "logs", "loop"))
	if err != nil || info.Type != client.FileTypeDirectory {
		t.Errorf("stat of the link answered %+v (%v), want the directory it leads to", info, err)
	}
}

// Pulling a tree to the remote system: a recursive listing, then one read
// per file. Each read can be resumed, which an archive cannot.
func TestTreeIsPulledFileByFile(t *testing.T) {
	covers(t, "FILE-3", "FILE-2", "ADR 0032")
	t.Parallel()
	agent := startAgent(t)
	root := buildTree(t, agent)
	entries, err := agent.Client.ListFiles(context.Background(), root, client.ListFilesOptions{Recursive: true})
	if err != nil {
		t.Fatal(err)
	}
	pulled := map[string]string{}
	for _, entry := range entries {
		relative, _ := filepath.Rel(root, entry.Path)
		if entry.Type == client.FileTypeFile {
			pulled[filepath.ToSlash(relative)] = download(t, agent, entry.Path, 0)
		}
	}
	want := map[string]string{"b.log": "b", "a.txt": "aa", "logs/run.log": "run", "logs/old/x.log": ""}
	if len(pulled) != len(want) {
		t.Fatalf("pulled %q, want %q", pulled, want)
	}
	for name, content := range want {
		if pulled[name] != content {
			t.Errorf("%s was pulled as %q, want %q", name, pulled[name], content)
		}
	}
}

// A directory that holds something is removed only when the client says
// recursive, and then with everything in it.
func TestDirectoryIsRemovedRecursively(t *testing.T) {
	covers(t, "FILE-3", "ADR 0032")
	t.Parallel()
	agent := startAgent(t)
	ctx := context.Background()
	root := buildTree(t, agent)

	requireErrorCode(t, agent.Client.RemoveFile(ctx, root, false), http.StatusConflict, "directory_not_empty")
	if got := namesIn(t, root); len(got) != 4 {
		t.Fatalf("the refused removal left %q", got)
	}
	if err := agent.Client.RemoveFile(ctx, filepath.Join(root, "empty"), false); err != nil {
		t.Errorf("removing an empty directory: %v", err)
	}
	if err := agent.Client.RemoveFile(ctx, filepath.Join(root, "logs"), true); err != nil {
		t.Fatalf("removing a directory with what is in it: %v", err)
	}
	if got := namesIn(t, root); !slices.Equal(got, []string{"a.txt", "b.log"}) {
		t.Errorf("after the removals the tree holds %q, want the two files", got)
	}
	// Recursive on a file removes the file.
	if err := agent.Client.RemoveFile(ctx, filepath.Join(root, "a.txt"), true); err != nil {
		t.Errorf("removing a file with recursive: %v", err)
	}
	if err := agent.Client.RemoveFile(ctx, root, true); err != nil || exists(root) {
		t.Errorf("removing the tree: %v, still there: %v", err, exists(root))
	}
}

// A directory arrives as one tar archive that a standard reader unpacks,
// with names relative to the directory.
func TestDirectoryIsDownloadedAsOneArchive(t *testing.T) {
	covers(t, "FILE-4", "ADR 0032")
	t.Parallel()
	agent := startAgent(t)
	root := buildTree(t, agent)
	// A file larger than one block of the archive and than one buffer.
	large := strings.Repeat("0123456789abcdef", 20_000)
	writeLocal(t, filepath.Join(root, "logs", "large.bin"), large)

	archive, err := agent.Client.ArchiveDirectory(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	got := map[string]string{}
	reader := tar.NewReader(archive)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("reading the archive: %v", err)
		}
		switch header.Typeflag {
		case tar.TypeDir:
			got[header.Name] = "(directory)"
		case tar.TypeReg:
			content, err := io.ReadAll(reader)
			if err != nil {
				t.Fatalf("reading %s from the archive: %v", header.Name, err)
			}
			got[header.Name] = string(content)
		default:
			t.Errorf("the archive holds %s with the type %q", header.Name, header.Typeflag)
		}
		if header.Uname != "" || header.Gname != "" || header.ModTime.IsZero() {
			t.Errorf("%s: owner %q, group %q, time %s; want no owner and a time", header.Name, header.Uname, header.Gname, header.ModTime)
		}
	}
	want := map[string]string{
		"a.txt": "aa", "b.log": "b", "empty/": "(directory)", "logs/": "(directory)", "logs/large.bin": large,
		"logs/old/": "(directory)", "logs/old/x.log": "", "logs/run.log": "run",
	}
	if len(got) != len(want) {
		t.Errorf("the archive holds %d entries, want %d", len(got), len(want))
	}
	for name, content := range want {
		if stored, found := got[name]; !found || stored != content {
			t.Errorf("%s: in the archive: %v, with %d bytes; want %d bytes", name, found, len(stored), len(content))
		}
	}
}
