package state

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestWriteListenFile(t *testing.T) {
	layout := NewLayout(filepath.Join(t.TempDir(), "state"))
	info := ListenInfo{
		Address:   "127.0.0.1:50123",
		PID:       4312,
		StartedAt: time.Date(2026, 12, 7, 10, 15, 0, 123000000, time.UTC),
	}
	if err := WriteListenFile(layout, info); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(layout.ListenFile())
	if err != nil {
		t.Fatal(err)
	}
	want := `{"address":"127.0.0.1:50123","pid":4312,"started_at":"2026-12-07T10:15:00.123Z"}` + "\n"
	if string(data) != want {
		t.Errorf("listen.json = %q, want %q", data, want)
	}
}

// A file left by an earlier agent is replaced, and the temporary file does
// not stay behind.
func TestWriteListenFileReplacesStaleFile(t *testing.T) {
	layout := NewLayout(t.TempDir())
	for _, address := range []string{"127.0.0.1:1", "127.0.0.1:2"} {
		if err := WriteListenFile(layout, ListenInfo{Address: address, PID: 1}); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(layout.AgentDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "listen.json" {
		t.Errorf("agent directory holds %v, want only listen.json", entries)
	}
	data, _ := os.ReadFile(layout.ListenFile())
	if want := `"address":"127.0.0.1:2"`; !strings.Contains(string(data), want) {
		t.Errorf("listen.json = %q, want it to contain %s", data, want)
	}
}

func TestDurableWriteRequiresParent(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing")
	if err := WriteFileDurable(filepath.Join(dir, "record.json"), nil); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing directory: %v", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("parent was recreated: %v", err)
	}
}

// Records are written whole or not at all: a reader never finds half a file
// under the record's name, and nothing temporary stays behind.
func TestWriteFile(t *testing.T) {
	writers := map[string]func(string, []byte) error{"atomic": WriteFileAtomic, "durable": WriteFileDurable}
	for name, write := range writers {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "record.json")
			for _, content := range []string{"first", "the second is longer", ""} {
				if err := write(path, []byte(content)); err != nil {
					t.Fatal(err)
				}
				requireContents(t, path, content)
			}
			requireNoTemporaryFiles(t, path)
		})
	}
}

// TestConcurrentStaging keeps all temporary files live until publication.
// A PID-only name collides even when the scheduler runs the writers in turn.
func TestConcurrentStaging(t *testing.T) {
	for name, flush := range map[string]bool{"atomic": false, "durable": true} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "record.json")
			if err := os.WriteFile(path, []byte("old"), FileMode); err != nil {
				t.Fatal(err)
			}

			var staged [8]string
			content := func(i int) string { return strings.Repeat(fmt.Sprintf("writer %d;", i), i+1) }
			var group sync.WaitGroup
			for i := range staged {
				group.Go(func() {
					temporary, err := stageFile(path, []byte(content(i)), flush)
					if err != nil {
						t.Errorf("writer %d: %v", i, err)
					}
					staged[i] = temporary
				})
			}
			group.Wait()
			if t.Failed() {
				return
			}

			requireContents(t, path, "old")
			seen := make(map[string]bool)
			for _, temporary := range staged {
				if seen[temporary] {
					t.Fatalf("writers shared temporary file %q", temporary)
				}
				seen[temporary] = true
			}
			for i, temporary := range staged {
				requireContents(t, temporary, content(i))
				if err := RenameReplacing(temporary, path); err != nil {
					t.Fatal(err)
				}
				requireContents(t, path, content(i))
			}
			requireNoTemporaryFiles(t, path)
		})
	}
}

func requireContents(t *testing.T, path, want string) {
	t.Helper()
	if got, err := os.ReadFile(path); err != nil || string(got) != want {
		t.Fatalf("%s holds %q (%v), want %q", path, got, err, want)
	}
}

func requireNoTemporaryFiles(t *testing.T, path string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != filepath.Base(path) {
		t.Fatalf("directory holds %v, want only %s", entries, filepath.Base(path))
	}
}

func TestWriteFileFailsWhereItCannotWrite(t *testing.T) {
	// A file where the directory should be.
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileDurable(filepath.Join(blocker, "record.json"), []byte("x")); err == nil {
		t.Error("no error for a path below a file")
	}
}
