package follow

import (
	"bytes"
	"compress/flate"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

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

type baselineCursors struct {
	Empty    string `json:"empty"`
	Multiple string `json:"multiple"`
}

// TestGenerateCursors runs in the producer checkout. Never refresh saved
// cursors as part of checking the reader.
func TestGenerateCursors(t *testing.T) {
	dir := os.Getenv("FOLLOW_CURSOR_OUTPUT")
	if dir == "" {
		t.Skip("see testdata/compatibility/README.md")
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, platform := range []string{"unix", "windows"} {
		data, err := json.MarshalIndent(baselineCursors{
			Empty:    encodeCursor([]position{}),
			Multiple: encodeCursor(baselinePositions(platform)),
		}, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, platform+".json"), append(data, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReadBaselineCursors(t *testing.T) {
	platform := "unix"
	if runtime.GOOS == "windows" {
		platform = "windows"
	}
	data, err := os.ReadFile(filepath.Join("testdata", "compatibility", "baseline", platform+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var saved baselineCursors
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		text string
		want []position
	}{
		"empty":    {saved.Empty, []position{}},
		"multiple": {saved.Multiple, baselinePositions(platform)},
	} {
		got, err := decodeCursor(tc.text)
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %+v, %v, want %+v", name, got, err, tc.want)
		}
	}
}

// Read literal version 1 keys independently of the production JSON tags.
// An older reader can ignore any additional fields.
func TestWriteVersionOneCursors(t *testing.T) {
	for _, want := range [][]position{{}, baselinePositions("unix"), baselinePositions("windows")} {
		text := (&Follower{resume: want}).Cursor()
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
