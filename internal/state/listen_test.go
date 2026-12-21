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
				if got, err := os.ReadFile(path); err != nil || string(got) != content {
					t.Errorf("the file holds %q (%v), want %q", got, err, content)
				}
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 || entries[0].Name() != "record.json" {
				t.Errorf("the directory holds %v, want only record.json", entries)
			}
		})
	}
}

// Several goroutines of one agent write the same record at the same moment:
// two stop requests for one process do, and so do two readers that both find
// a runner gone. Every write succeeds, and the file holds the whole content
// of one of them.
//
// The temporary name used to be the same for every writer in a process. Two
// writers then wrote into one temporary file, and the one that renamed it
// second found it gone.
func TestWriteFileFromSeveralGoroutines(t *testing.T) {
	writers := map[string]func(string, []byte) error{"atomic": WriteFileAtomic, "durable": WriteFileDurable}
	for name, write := range writers {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "record.json")
			const goroutines, rounds = 8, 25
			// Contents of different lengths, so that one written over
			// another would show.
			content := func(g int) string { return strings.Repeat(fmt.Sprintf("writer %d;", g), 50*(g+1)) }
			var group sync.WaitGroup
			failed := make(chan error, goroutines*rounds)
			for g := range goroutines {
				group.Go(func() {
					for range rounds {
						if err := write(path, []byte(content(g))); err != nil {
							failed <- err
						}
					}
				})
			}
			group.Wait()
			close(failed)
			for err := range failed {
				t.Errorf("a write failed: %v", err)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			whole := false
			for g := range goroutines {
				whole = whole || string(got) == content(g)
			}
			if !whole {
				t.Errorf("the file holds %d bytes that are not the content of one writer: %.60q...", len(got), got)
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 || entries[0].Name() != "record.json" {
				t.Errorf("the directory holds %v, want only record.json", entries)
			}
		})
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
