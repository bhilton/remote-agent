package agentlog

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"sort"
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

// writeFiles creates files with the given names in dir.
func writeFiles(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// The oldest files are the ones with the lowest sequence numbers, whatever
// their start times say. A file that is not named like a log file is not
// the agent's to count or to delete.
func TestDeletesOldestFilesBeyondLimit(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir,
		"agent-20250103T000000Z-000001.log",
		"agent-20250101T000000Z-000002.log",
		"agent-20250102T000000Z-000003.log",
		"agent-notes.log",
		"notes.txt",
	)
	openLog(t, Options{Dir: dir, Start: testStart, Level: slog.LevelInfo, MaxFileBytes: 1 << 20, MaxFiles: 2})
	want := []string{
		"agent-20250102T000000Z-000003.log",
		"agent-20261207T101500Z-000004.log",
		"agent-notes.log",
		"notes.txt",
	}
	if got := logFiles(t, dir); !reflect.DeepEqual(got, want) {
		t.Errorf("files = %v, want %v", got, want)
	}
}

// Files with the same number are ordered by name. Agents that ran at the
// same time can share a number, and a version that began every start at 1
// wrote only such files.
func TestFilesWithTheSameNumberGoByName(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir,
		"agent-20250101T000000Z-000001.log",
		"agent-20250102T000000Z-000001.log",
		"agent-20250103T000000Z-000001.log",
	)
	openLog(t, Options{Dir: dir, Start: testStart, Level: slog.LevelInfo, MaxFileBytes: 1 << 20, MaxFiles: 2})
	want := []string{
		"agent-20250103T000000Z-000001.log",
		"agent-20261207T101500Z-000002.log",
	}
	if got := logFiles(t, dir); !reflect.DeepEqual(got, want) {
		t.Errorf("files = %v, want %v", got, want)
	}
}

// A second agent in the same directory, as during an update, can take a
// higher number than the file this agent is writing. That file is then the
// oldest, and it must survive pruning all the same.
func TestNeverDeletesTheFileItIsWriting(t *testing.T) {
	dir := t.TempDir()
	log := openLog(t, Options{Dir: dir, Start: testStart, Level: slog.LevelInfo, MaxFileBytes: 1 << 20, MaxFiles: 1})
	writeFiles(t, dir, "agent-20261207T101501Z-000002.log")
	log.files.prune()
	log.Logger.Info("still here")
	want := []string{"agent-20261207T101500Z-000001.log"}
	if got := logFiles(t, dir); !reflect.DeepEqual(got, want) {
		t.Errorf("files = %v, want %v", got, want)
	}
}

// Two agents that start in the same second and find the same highest number
// want the same name. The one that comes second takes the next number.
func TestTakesTheNextNumberWhenTheNameIsTaken(t *testing.T) {
	dir := t.TempDir()
	log := openLog(t, Options{Dir: dir, Start: testStart, Level: slog.LevelInfo, MaxFileBytes: 1 << 20, MaxFiles: 10})
	writeFiles(t, dir, "agent-20261207T101500Z-000002.log")
	file, sequence, err := log.files.createAfter(1)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if want := "agent-20261207T101500Z-000003.log"; sequence != 3 || filepath.Base(file.Name()) != want {
		t.Errorf("created %s with number %d, want %s", filepath.Base(file.Name()), sequence, want)
	}
}

func TestSequenceOf(t *testing.T) {
	for name, want := range map[string]int{
		"agent-20261207T101500Z-000001.log":               1,
		"agent-20261207T101500Z-1000000.log":              1000000,
		"agent-20261207T101500Z-12.log":                   12,
		"agent-20261207T101500Z-.log":                     -1,
		"agent-20261207T101500Z-+00001.log":               -1,
		"agent-20261207T101500Z-000001.txt":               -1,
		"agent-notes.log":                                 -1,
		"agent-.log":                                      -1,
		"other-20261207T101500Z-000001.log":               -1,
		"agent-20261207T101500Z-99999999999999999999.log": -1,
	} {
		sequence, ok := sequenceOf(name)
		if want < 0 && ok || want >= 0 && (!ok || sequence != want) {
			t.Errorf("sequenceOf(%q) = %d, %v; want %d", name, sequence, ok, want)
		}
	}
}

// messages returns the "msg" of every line in the log files of dir, in the
// order of the file names.
func messages(t *testing.T, dir string) []string {
	t.Helper()
	var found []string
	for _, name := range logFiles(t, dir) {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		for _, text := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
			var line struct {
				Msg string `json:"msg"`
			}
			if err := json.Unmarshal([]byte(text), &line); err != nil {
				t.Fatalf("%s holds %q, which is not a log line: %v", name, text, err)
			}
			found = append(found, line.Msg)
		}
	}
	return found
}

// oneLinePerFile is a size limit that every line of these tests exceeds, so
// that each line starts a file of its own.
const oneLinePerFile = 10

// After the clock went back, the files of the run that is writing have
// earlier names than files left from before. The run must keep its own
// newest files and delete the old ones, not the other way round: by name it
// once deleted what it had just written and kept the old files for good.
func TestKeepsItsNewestFilesWhenClockWentBack(t *testing.T) {
	dir := t.TempDir()
	before := openLog(t, Options{Dir: dir, Start: testStart.AddDate(1, 0, 0), Level: slog.LevelInfo, MaxFileBytes: oneLinePerFile, MaxFiles: 3})
	before.Logger.Info("old 1")
	before.Logger.Info("old 2")
	_ = before.Close()

	log := openLog(t, Options{Dir: dir, Start: testStart, Level: slog.LevelInfo, MaxFileBytes: oneLinePerFile, MaxFiles: 3})
	for i := 1; i <= 12; i++ {
		log.Logger.Info(fmt.Sprintf("new %d", i))
	}
	got := messages(t, dir)
	sort.Strings(got)
	if want := []string{"new 10", "new 11", "new 12"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the files hold %v, want %v", got, want)
	}
}

// The same across agent starts. A file written under a later clock must not
// outlive the files of the runs that came after it: the log of the run
// before this one is the one most worth keeping.
func TestFilesFromALaterClockDoNotOutliveLaterRuns(t *testing.T) {
	dir := t.TempDir()
	run := func(start time.Time, message string) {
		t.Helper()
		log := openLog(t, Options{Dir: dir, Start: start, Level: slog.LevelInfo, MaxFileBytes: 1 << 20, MaxFiles: 2})
		log.Logger.Info(message)
		_ = log.Close()
	}
	run(testStart.AddDate(1, 0, 0), "first, under a clock a year ahead")
	run(testStart, "second")
	run(testStart.Add(time.Hour), "third")
	got := messages(t, dir)
	sort.Strings(got)
	if want := []string{"second", "third"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the files hold %v, want %v", got, want)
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
