package follow

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// logDir is a directory in which a test plays the program that writes
// logs.
type logDir struct {
	t    *testing.T
	root string
}

func newLogDir(t *testing.T) *logDir {
	t.Helper()
	return &logDir{t: t, root: t.TempDir()}
}

func (d *logDir) path(name string) string {
	return filepath.Join(d.root, name)
}

// write creates or replaces a file. An existing file is emptied in place
// and keeps its identity.
func (d *logDir) write(name, content string) {
	d.t.Helper()
	if err := os.WriteFile(d.path(name), []byte(content), 0o644); err != nil {
		d.t.Fatal(err)
	}
}

func (d *logDir) append(name, content string) {
	d.t.Helper()
	file, err := os.OpenFile(d.path(name), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		d.t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.WriteString(content); err != nil {
		d.t.Fatal(err)
	}
}

func (d *logDir) rename(from, to string) {
	d.t.Helper()
	if err := os.Rename(d.path(from), d.path(to)); err != nil {
		d.t.Fatal(err)
	}
}

func (d *logDir) remove(name string) {
	d.t.Helper()
	if err := os.Remove(d.path(name)); err != nil {
		d.t.Fatal(err)
	}
}

// follower returns a Follower for the patterns, which are names in the
// directory, and gives up its files when the test ends: on Windows the
// directory cannot be removed before that.
func (d *logDir) follower(cursor string, patterns ...string) *Follower {
	d.t.Helper()
	full := make([]string, len(patterns))
	for i, pattern := range patterns {
		full[i] = d.path(pattern)
	}
	f, err := New(full, cursor)
	if err != nil {
		d.t.Fatal(err)
	}
	d.t.Cleanup(f.Close)
	return f
}

// pass runs passes until nothing more is to be delivered at once and
// returns the events as lines, without the cursors. Data that follows data
// of the same file is joined, so that a test does not depend on how the
// bytes were cut into events.
//
//	found 1 app.log@0
//	data 1 @0 "one\n"
//	renamed 1 app.log.1
//	rotated 1, truncated 1, removed 1
//	lost app.log@4
//	error app.log
func (d *logDir) pass(f *Follower) []string {
	d.t.Helper()
	var lines []string
	var lastData *dataLine
	emit := func(event Event) error {
		name := strings.TrimPrefix(event.Path, d.root+string(filepath.Separator))
		if event.Kind != Data && event.Kind != Cursor {
			lastData = nil
		}
		switch event.Kind {
		case Cursor:
		case Data:
			if lastData != nil && lastData.file == event.File && lastData.end == event.Offset {
				lastData.content += string(event.Data)
				lastData.end += int64(len(event.Data))
				lines[lastData.line] = lastData.String()
				break
			}
			lastData = &dataLine{line: len(lines), file: event.File, start: event.Offset,
				end: event.Offset + int64(len(event.Data)), content: string(event.Data)}
			lines = append(lines, lastData.String())
		case Found, Lost:
			lines = append(lines, fmt.Sprintf("%s %s%s@%d", event.Kind, number(event.File), name, event.Offset))
		case Rotated, Removed:
			lines = append(lines, fmt.Sprintf("%s %d@%d", event.Kind, event.File, event.Offset))
		case Renamed:
			lines = append(lines, fmt.Sprintf("renamed %d %s", event.File, name))
		case Problem:
			lines = append(lines, "error "+number(event.File)+name)
		default:
			lines = append(lines, fmt.Sprintf("%s %d", event.Kind, event.File))
		}
		return nil
	}
	for {
		_, more, err := f.Pass(emit)
		if err != nil {
			d.t.Fatal(err)
		}
		if !more {
			return lines
		}
	}
}

func number(file int) string {
	if file == 0 {
		return ""
	}
	return fmt.Sprintf("%d ", file)
}

type dataLine struct {
	line       int
	file       int
	start, end int64
	content    string
}

func (l *dataLine) String() string {
	content := l.content
	if len(content) > 40 {
		content = fmt.Sprintf("%d bytes", len(content))
	}
	return fmt.Sprintf("data %d @%d %q", l.file, l.start, content)
}

// expect fails the test unless the next pass delivers exactly the wanted
// lines.
func (d *logDir) expect(f *Follower, want ...string) {
	d.t.Helper()
	got := d.pass(f)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		d.t.Fatalf("the pass delivered\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}
