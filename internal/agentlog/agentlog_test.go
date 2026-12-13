package agentlog

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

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
	log := openLog(t, Options{Dir: dir, Stderr: &stderr})

	// A zone other than UTC proves that the time is converted.
	previous := time.Local
	time.Local = time.FixedZone("test", 5*60*60)
	t.Cleanup(func() { time.Local = previous })

	log.Logger.Debug("below the level")
	log.Logger.Info("agent starting", "process_id", "p1")

	data, err := os.ReadFile(filepath.Join(dir, "agent-000001.log"))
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

// A line that fits exactly stays in the file. Even an oversized line
// gets a file of its own, so the reader never has to join fragments.
func TestRotationKeepsLinesWhole(t *testing.T) {
	dir := t.TempDir()
	log := openLog(t, Options{Dir: dir})
	const limit = 10 << 20
	line := bytes.Repeat([]byte("x"), limit+1)
	for _, n := range []int{1, limit - 1, 1, limit + 1, 1} {
		line[n-1] = '\n'
		if _, err := log.files.Write(line[:n]); err != nil {
			t.Fatal(err)
		}
		line[n-1] = 'x'
	}
	for i, want := range []int64{limit, 1, limit + 1, 1} {
		name := fmt.Sprintf("agent-%06d.log", i+1)
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if info.Size() != want {
			t.Errorf("%s has %d bytes, want %d", name, info.Size(), want)
		}
	}
}

// writeFiles creates files with the given names in dir.
func writeFiles(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// A second agent can pass the current writer during an update. Prune
// the oldest other log, leaving unrelated files and the writer alone.
func TestPruneKeepsCurrentAndUnrelatedFiles(t *testing.T) {
	dir := t.TempDir()
	log := openLog(t, Options{Dir: dir})
	for n := 2; n <= 11; n++ {
		writeFiles(t, dir, fmt.Sprintf("agent-%06d.log", n))
	}
	writeFiles(t, dir, "agent-notes-000001.log")
	log.files.prune()
	names := logFiles(t, dir)
	if len(names) != 11 || names[0] != "agent-000001.log" || names[1] != "agent-000003.log" || names[10] != "agent-notes-000001.log" {
		t.Errorf("after pruning got %v, want only agent-000002.log removed", names)
	}
}

// When two agents choose the same number, the second takes the next one.
func TestTakesTheNextNumberWhenTheNameIsTaken(t *testing.T) {
	dir := t.TempDir()
	log := openLog(t, Options{Dir: dir})
	writeFiles(t, dir, "agent-000002.log")
	file, sequence, err := log.files.createAfter(1)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if want := "agent-000003.log"; sequence != 3 || filepath.Base(file.Name()) != want {
		t.Errorf("created %s with number %d, want %s", filepath.Base(file.Name()), sequence, want)
	}
}

func TestSequenceOf(t *testing.T) {
	for name, want := range map[string]int{
		"agent-000001.log":                  1,
		"agent-1000000.log":                 1000000,
		"agent-12.log":                      -1,
		"agent-0000001.log":                 -1,
		"agent-000000.log":                  -1,
		"agent-20261207T101500Z-000001.log": -1,
		"agent-.log":                        -1,
		"agent-+00001.log":                  -1,
		"agent-000001.txt":                  -1,
		"agent-notes.log":                   -1,
		"other-20261207T101500Z-000001.log": -1,
		"agent-99999999999999999999.log":    -1,
	} {
		sequence, ok := sequenceOf(name)
		if want < 0 && ok || want >= 0 && (!ok || sequence != want) {
			t.Errorf("sequenceOf(%q) = %d, %v; want %d", name, sequence, ok, want)
		}
	}
}

// Two agents can share a state location for a moment during an update.
func TestConcurrentWritersHaveSeparateLogs(t *testing.T) {
	dir := t.TempDir()
	opts := Options{Dir: dir}
	first := openLog(t, opts)
	second := openLog(t, opts)
	first.Logger.Info("first")
	second.Logger.Info("second")
	for name, want := range map[string]string{
		"agent-000001.log": "first",
		"agent-000002.log": "second",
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
