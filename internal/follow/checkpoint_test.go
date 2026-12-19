package follow

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bhilton/remote-agent/internal/files"
)

func TestCheckpointLeavesInterveningAppendForResume(t *testing.T) {
	d := newLogDir(t)
	const size = 8 << 20
	d.write("a", strings.Repeat("x", size-1)+"y")
	d.write("b", "")
	f := d.follower("", "*")
	var events []Event
	emit := func(e Event) error {
		events = append(events, e)
		if e.Kind == Found {
			d.append(filepath.Base(e.Path), "new")
		}
		return nil
	}
	if err := f.Run(t.Context(), RunOptions{Once: true, StartAtEnd: true}, emit, noFlush); err != nil {
		t.Fatal(err)
	}
	if len(events) != 3 || events[0].Kind != Found || events[0].Offset != size || events[1].Kind != Found || events[1].Offset != 0 || events[2].Kind != Cursor {
		t.Fatalf("expected two ends and a cursor, got %d events", len(events))
	}
	cursor := events[2].Cursor
	d.expect(d.follower(cursor, "*"), "found 1 a@8388608", "found 2 b@0", `data 1 @8388608 "new"`, `data 2 @0 "new"`)
}

func TestCheckpointHonorsIdentityAndLimit(t *testing.T) {
	d := newLogDir(t)
	for i := range MaxFiles + 2 {
		d.write(fmt.Sprintf("%04d", i), "old")
	}
	if err := os.Link(d.path("0000"), d.path("0000.alias")); err != nil {
		t.Fatal(err)
	}
	f := d.follower("", "*")
	var events kinds
	if err := f.Run(t.Context(), RunOptions{Once: true, StartAtEnd: true}, events.emit, noFlush); err != nil {
		t.Fatal(err)
	}
	positions, err := decodeCursor(f.Cursor())
	if err != nil || len(positions) != MaxFiles || positions[1].Path != d.path("0001") || events.count(Problem) != 1 || events.count(Data) != 0 {
		t.Fatalf("expected %d distinct positions and one error, got %d positions, %d errors, %d data events, error %v", MaxFiles, len(positions), events.count(Problem), events.count(Data), err)
	}
}

func TestCheckpointOmitsFileThatShrankBeforeTrailRead(t *testing.T) {
	d := newLogDir(t)
	d.write("app", "old")
	f := d.follower("", "app")
	file, err := files.Open(d.path("app"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	held, err := files.Inspect(file)
	if err != nil {
		t.Fatal(err)
	}
	d.write("app", "x")
	var events []Event
	err = f.checkpointFile(func(e Event) error { events = append(events, e); return nil }, file, held)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Kind != Problem || events[0].Path != d.path("app") || events[0].Message == "" {
		t.Fatalf("expected a file error, got %+v", events)
	}
	if _, err := file.Stat(); err == nil {
		t.Error("failed handle still open")
	}
	if positions, err := decodeCursor(f.Cursor()); err != nil || len(positions) != 0 {
		t.Fatalf("want empty checkpoint, got %v, %v", positions, err)
	}
}

type recordedRead struct {
	calls, length int
	offset        int64
}

func (r *recordedRead) ReadAt(p []byte, off int64) (int, error) {
	r.calls++
	r.length = len(p)
	r.offset = off
	return len(p), nil
}

func TestCheckpointTrailReadBound(t *testing.T) {
	const end = 1 << 40
	var r recordedRead
	d := newDelivery(nil, end)
	if err := d.readTrail(&r); err != nil {
		t.Fatal(err)
	}
	if r.calls != 1 || r.length != 256 || r.offset != end-256 {
		t.Fatalf("want a single read of the last 256 bytes, got %+v", r)
	}
}

func TestCheckpointDetectsSameLengthRewriteOnResume(t *testing.T) {
	d := newLogDir(t)
	d.write("app", "one")
	f := d.follower("", "app")
	var events kinds
	if err := f.Run(t.Context(), RunOptions{Once: true, StartAtEnd: true}, events.emit, noFlush); err != nil {
		t.Fatal(err)
	}
	d.write("app", "two")
	d.expect(d.follower(f.Cursor(), "app"), "lost app@3", "found 1 app@0", `data 1 @0 "two"`)
}
