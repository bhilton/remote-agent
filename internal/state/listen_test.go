package state

import (
	"os"
	"path/filepath"
	"strings"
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
