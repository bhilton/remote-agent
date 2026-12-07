package agentlog

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

var testStart = time.Date(2026, 12, 7, 10, 15, 0, 0, time.UTC)

// logFiles returns the names in dir, sorted.
func logFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func openLog(t *testing.T, opts Options) *Log {
	t.Helper()
	log, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	return log
}

func TestLinesHaveTheDocumentedFields(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "agent", "log")
	var stderr bytes.Buffer
	log := openLog(t, Options{Dir: dir, Start: testStart, Level: slog.LevelInfo, MaxFileBytes: 1 << 20, MaxFiles: 10, Stderr: &stderr})

	// A zone other than UTC proves that the time is converted.
	previous := time.Local
	time.Local = time.FixedZone("test", 5*60*60)
	t.Cleanup(func() { time.Local = previous })

	log.Logger.Debug("below the level")
	log.Logger.Info("agent starting", "process_id", "p1")

	data, err := os.ReadFile(filepath.Join(dir, "agent-20261207T101500Z-000001.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, stderr.Bytes()) {
		t.Errorf("stderr copy differs from the file:\n%s\n%s", stderr.Bytes(), data)
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) != 1 {
		t.Fatalf("got %d lines, want 1 (debug is below the level): %q", len(lines), lines)
	}
	var line map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &line); err != nil {
		t.Fatal(err)
	}
	if line["level"] != "INFO" || line["msg"] != "agent starting" || line["process_id"] != "p1" {
		t.Errorf("unexpected line %v", line)
	}
	stamp, _ := line["time"].(string)
	if _, err := time.Parse(time.RFC3339, stamp); err != nil || !strings.HasSuffix(stamp, "Z") {
		t.Errorf("time %q is not RFC 3339 in UTC (%v)", stamp, err)
	}
}

func TestStartsNewFileAtSizeLimitWithoutSplittingLines(t *testing.T) {
	dir := t.TempDir()
	log := openLog(t, Options{Dir: dir, Start: testStart, Level: slog.LevelInfo, MaxFileBytes: 300, MaxFiles: 100})
	for i := 0; i < 10; i++ {
		log.Logger.Info(strings.Repeat("x", 100), "n", i)
	}
	names := logFiles(t, dir)
	if len(names) < 3 {
		t.Fatalf("got files %v, want several", names)
	}
	total := 0
	for i, name := range names {
		want := fmt.Sprintf("agent-20261207T101500Z-%06d.log", i+1)
		if name != want {
			t.Errorf("file %d is %q, want %q", i, name, want)
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if len(data) > 300 {
			t.Errorf("%s has %d bytes, over the limit of 300", name, len(data))
		}
		for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
			if !json.Valid([]byte(line)) {
				t.Errorf("%s holds a partial line: %q", name, line)
			}
			total++
		}
	}
	if total != 10 {
		t.Errorf("found %d lines across the files, want 10", total)
	}
}

// A line longer than the limit still has to be written somewhere. It gets a
// file of its own instead of being dropped or split.
func TestLineLongerThanLimitIsKept(t *testing.T) {
	dir := t.TempDir()
	log := openLog(t, Options{Dir: dir, Start: testStart, Level: slog.LevelInfo, MaxFileBytes: 50, MaxFiles: 100})
	log.Logger.Info(strings.Repeat("x", 200))
	log.Logger.Info(strings.Repeat("y", 200))
	if names := logFiles(t, dir); len(names) != 2 {
		t.Errorf("got files %v, want one per line", names)
	}
}

func TestDeletesOldestFilesBeyondLimit(t *testing.T) {
	dir := t.TempDir()
	old := []string{
		"agent-20250101T000000Z-000001.log",
		"agent-20250102T000000Z-000001.log",
		"agent-20250103T000000Z-000001.log",
		"notes.txt",
	}
	for _, name := range old {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	openLog(t, Options{Dir: dir, Start: testStart, Level: slog.LevelInfo, MaxFileBytes: 1 << 20, MaxFiles: 2})
	want := []string{
		"agent-20250103T000000Z-000001.log",
		"agent-20261207T101500Z-000001.log",
		"notes.txt",
	}
	if got := logFiles(t, dir); !reflect.DeepEqual(got, want) {
		t.Errorf("files = %v, want %v", got, want)
	}
}

// The clock of a system under test can jump backwards, so the current file
// can have the oldest name. It must survive pruning.
func TestNeverDeletesCurrentFileWhenClockWentBack(t *testing.T) {
	dir := t.TempDir()
	newer := "agent-20270101T000000Z-000001.log"
	if err := os.WriteFile(filepath.Join(dir, newer), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	log := openLog(t, Options{Dir: dir, Start: testStart, Level: slog.LevelInfo, MaxFileBytes: 1 << 20, MaxFiles: 1})
	log.Logger.Info("still here")
	want := []string{"agent-20261207T101500Z-000001.log"}
	if got := logFiles(t, dir); !reflect.DeepEqual(got, want) {
		t.Errorf("files = %v, want %v", got, want)
	}
}

// Two agents can share a state location for a moment during an update. Each
// keeps its own file even when both started in the same second.
func TestSecondLogWithSameStartTimeTakesNextName(t *testing.T) {
	dir := t.TempDir()
	opts := Options{Dir: dir, Start: testStart, Level: slog.LevelInfo, MaxFileBytes: 1 << 20, MaxFiles: 10}
	first := openLog(t, opts)
	second := openLog(t, opts)
	first.Logger.Info("first")
	second.Logger.Info("second")
	for name, want := range map[string]string{
		"agent-20261207T101500Z-000001.log": "first",
		"agent-20261207T101500Z-000002.log": "second",
	} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), `"msg":"`+want+`"`) || strings.Count(string(data), "\n") != 1 {
			t.Errorf("%s = %q, want only the %s line", name, data, want)
		}
	}
}
