package follow

import (
	"bytes"
	"compress/flate"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"testing"

	"github.com/bhilton/remote-agent/internal/buildinfo"
	"github.com/bhilton/remote-agent/internal/files"
)

const (
	shortTail = "2c8b08da5ce60398"
	longTail  = "81bfa44d730b925a"
)

func baselinePositions(platform string) []position {
	paths := []string{"/logs/empty", "/logs/été", "/archive/long"}
	if platform == "windows" {
		paths = []string{`C:\logs\empty`, `C:\logs\été`, `\\server\archive\long`}
	}
	return []position{
		{Path: paths[0], Identity: "1-2"},
		{Path: paths[1], Identity: "ab-10000000c", Offset: 4, Tail: shortTail},
		{Path: paths[2], Identity: "cd-ef", Offset: 1<<32 + 1, Tail: longTail},
	}
}

type cursorProducer struct {
	Revision string `json:"revision"`
	Version  string `json:"version"`
	Platform string `json:"platform"`
}

// Keep the fixture independent of the cursor's wire keys.
type expectedPosition struct {
	Path     string `json:"path"`
	Identity string `json:"identity"`
	Offset   int64  `json:"offset"`
	Tail     string `json:"tail"`
}

type cursorFixture struct {
	cursorProducer
	Empty    string             `json:"empty"`
	Multiple string             `json:"multiple"`
	Expected []expectedPosition `json:"expected"`
}

func makeCursorFixture(producer cursorProducer, positions []position) cursorFixture {
	saved := cursorFixture{cursorProducer: producer, Empty: encodeCursor([]position{}), Multiple: encodeCursor(positions)}
	for _, p := range positions {
		saved.Expected = append(saved.Expected, expectedPosition{p.Path, p.Identity, p.Offset, p.Tail})
	}
	return saved
}

// TestGenerateCursors runs in the producer checkout. Never refresh saved
// cursors as part of checking the reader.
func TestGenerateCursors(t *testing.T) {
	dir := os.Getenv("FOLLOW_CURSOR_OUTPUT")
	if dir == "" {
		t.Skip("see testdata/compatibility/README.md")
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		t.Fatal("missing build information")
	}
	producer := cursorProducer{Version: buildinfo.Version, Platform: runtime.GOOS + "/" + runtime.GOARCH}
	clean := false
	for _, setting := range info.Settings {
		switch setting.Key {
		case "vcs.revision":
			producer.Revision = setting.Value
		case "vcs.modified":
			clean = setting.Value == "false"
		}
	}
	if !clean || producer.Revision == "" || producer.Version == "" {
		t.Fatal("need a clean checkout with VCS stamping and a version")
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, platform := range []string{"unix", "windows"} {
		writeCursorFixture(t, dir, platform, makeCursorFixture(producer, baselinePositions(platform)))
	}
}

func writeCursorFixture(t *testing.T, dir, platform string, saved cursorFixture) {
	t.Helper()
	data, err := json.MarshalIndent(saved, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, platform+".json"), append(data, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReadHistoricalCursors(t *testing.T) {
	if err := checkCursorGenerations(t, filepath.Join("testdata", "compatibility")); err != nil {
		t.Fatal(err)
	}
}

func checkCursorGenerations(t *testing.T, root string) error {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	found := false
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		found = true
		t.Log("checking", entry.Name())
		if err := checkCursorPair(filepath.Join(root, entry.Name())); err != nil {
			return fmt.Errorf("%s: %w", entry.Name(), err)
		}
	}
	if !found {
		return fmt.Errorf("no historical cursor fixtures in %s", root)
	}
	return nil
}

func checkCursorPair(dir string) error {
	var producer cursorProducer
	for _, platform := range []string{"unix", "windows"} {
		data, err := os.ReadFile(filepath.Join(dir, platform+".json"))
		if err != nil {
			return err
		}
		var saved cursorFixture
		if err := json.Unmarshal(data, &saved); err != nil {
			return fmt.Errorf("%s: %w", platform, err)
		}
		if saved.Revision == "" || saved.Version == "" || saved.Platform == "" {
			return fmt.Errorf("%s: missing producer provenance", platform)
		}
		if platform == "unix" {
			producer = saved.cursorProducer
		} else if producer != saved.cursorProducer {
			return fmt.Errorf("mismatched producers %+v and %+v", producer, saved.cursorProducer)
		}
		if saved.Empty == "" || saved.Multiple == "" || len(saved.Expected) == 0 {
			return fmt.Errorf("%s: incomplete cursor fixture", platform)
		}
		// Decoding validates absolute paths against the host operating system.
		if (platform == "windows") == (runtime.GOOS == "windows") {
			if err := saved.checkPositions(); err != nil {
				return fmt.Errorf("%s: %w", platform, err)
			}
		}
	}
	return nil
}

func (saved cursorFixture) checkPositions() error {
	if got, err := decodeCursor(saved.Empty); err != nil || len(got) != 0 {
		return fmt.Errorf("empty: got %+v, %v", got, err)
	}
	got, err := decodeCursor(saved.Multiple)
	if err != nil || len(got) != len(saved.Expected) {
		return fmt.Errorf("multiple: got %+v, %v, want %+v", got, err, saved.Expected)
	}
	for i, p := range got {
		if (expectedPosition{p.Path, p.Identity, p.Offset, p.Tail}) != saved.Expected[i] {
			return fmt.Errorf("position %d: got %+v, want %+v", i, p, saved.Expected[i])
		}
	}
	return nil
}

func TestCursorGenerations(t *testing.T) {
	root := t.TempDir()
	if err := checkCursorGenerations(t, root); err == nil {
		t.Fatal("accepted empty root")
	}
	producer := cursorProducer{"revision", "version", "darwin/arm64"}
	unix := makeCursorFixture(producer, []position{{Path: "/log", Identity: "1-2"}})
	windows := makeCursorFixture(producer, []position{{Path: `C:\log`, Identity: "1-2"}})
	for _, name := range []string{"first", "second"} {
		dir := filepath.Join(root, name)
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		writeCursorFixture(t, dir, "unix", unix)
		if err := checkCursorGenerations(t, root); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("missing windows.json: %v", err)
		}
		writeCursorFixture(t, dir, "windows", windows)
	}
	if err := checkCursorGenerations(t, root); err != nil {
		t.Fatal(err)
	}
	second := filepath.Join(root, "second")
	windows.Version = "other"
	writeCursorFixture(t, second, "windows", windows)
	if err := checkCursorGenerations(t, root); err == nil || !strings.Contains(err.Error(), "mismatched producers") {
		t.Fatalf("different versions: %v", err)
	}
	windows.Version = producer.Version
	windows.Expected[0].Offset++
	unix.Expected[0].Offset++
	writeCursorFixture(t, second, "windows", windows)
	writeCursorFixture(t, second, "unix", unix)
	if err := checkCursorGenerations(t, root); err == nil || !strings.Contains(err.Error(), "second") || !strings.Contains(err.Error(), "position 0") {
		t.Fatalf("wrong expected offset: %v", err)
	}
}

// Read literal version 1 keys independently of the production JSON tags.
// An older reader can ignore any additional fields.
func TestWriteVersionOneCursors(t *testing.T) {
	for _, want := range [][]position{{}, baselinePositions("unix"), baselinePositions("windows")} {
		var f Follower
		for _, p := range want {
			f.pending = append(f.pending, pending{position: p})
		}
		text := f.Cursor()
		packed, err := base64.RawURLEncoding.DecodeString(text)
		if err != nil {
			t.Fatal(err)
		}
		r := flate.NewReader(bytes.NewReader(packed))
		data, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		if !json.Valid(data) {
			t.Fatalf("invalid cursor JSON: %q", data)
		}
		// A decimal like 1.0 would fail to decode into an older reader's integer.
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.UseNumber()
		var content map[string]any
		if err := decoder.Decode(&content); err != nil {
			t.Fatal(err)
		}
		positions, ok := content["f"].([]any)
		if content["v"] != json.Number("1") || !ok || len(positions) != len(want) {
			t.Fatalf("want version 1 and %d positions, got %s", len(want), data)
		}
		for i, p := range want {
			fields, _ := positions[i].(map[string]any)
			tail, present := fields["t"]
			offset := json.Number(strconv.FormatInt(p.Offset, 10))
			if fields["p"] != p.Path || fields["i"] != p.Identity || fields["o"] != offset ||
				present != (p.Offset > 0) || present && tail != p.Tail {
				t.Errorf("position %d: got %v, want %+v", i, fields, p)
			}
		}
	}
}

func TestVersionOnePosition(t *testing.T) {
	id := files.Identity{Volume: 0xab, Index: 0x10000000c}
	if got, err := files.ParseIdentity("ab-10000000c"); err != nil || got != id {
		t.Fatalf("identity: got %+v, %v, want %+v", got, err, id)
	}
	for _, tc := range []struct{ content, tail string }{
		{"", ""}, {"one\n", shortTail}, {"prefix" + strings.Repeat("0", 253) + "123", longTail},
	} {
		d := newLogDir(t)
		d.write("app.log", tc.content)
		f := d.follower("", "app.log")
		d.pass(f)
		if len(f.files) != 1 {
			t.Fatalf("following %d files, want one", len(f.files))
		}
		// Hold the identity fixed while exercising real delivery and tail selection.
		file := f.files[0]
		file.id = id
		want := position{Path: d.path("app.log"), Identity: "ab-10000000c", Offset: int64(len(tc.content)), Tail: tc.tail}
		if got := file.position(); got != want {
			t.Errorf("got %+v, want %+v", got, want)
		}
	}
}
