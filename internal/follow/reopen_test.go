package follow

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func cursorPositions(t *testing.T, cursor string) []position {
	t.Helper()
	positions, err := decodeCursor(cursor)
	if err != nil {
		t.Fatal(err)
	}
	return positions
}

func TestPendingResumeDuringRenameGap(t *testing.T) {
	d := newLogDir(t)
	d.write("app", "first")
	saved := d.cursorAfter("app")
	d.rename("app", "archive")
	d.append("archive", "tail")
	restore := d.blockResume("archive")
	f := d.follower(saved, "app")
	d.expect(f, "error app")
	if progress, more, err := f.Pass(func(Event) error { return nil }); progress || more || err != nil {
		t.Fatalf("repeated failure: progress %v, more %v, error %v", progress, more, err)
	}

	// A cached location outside the pattern cannot replace the logical
	// name in a cursor. New filters positions by the requested pattern.
	cursor := f.Cursor()
	if got, want := cursorPositions(t, cursor), cursorPositions(t, saved); !slices.Equal(got, want) {
		t.Fatalf("pending positions %v, want %v", got, want)
	}
	restore()
	for _, reader := range []*Follower{f, d.follower(cursor, "app")} {
		d.expect(reader, "found 1 app@5", `data 1 @5 "tail"`)
	}
}

func TestPendingResumeAbandonsFailedDrain(t *testing.T) {
	t.Run("poll", func(t *testing.T) { checkFailedDrain(t, true) })
	// A replacement can disappear before the next poll. A busy pass
	// that sees it must release the failed drain in that batch.
	t.Run("between polls", func(t *testing.T) { checkFailedDrain(t, false) })
}

func checkFailedDrain(t *testing.T, retry bool) {
	d := newLogDir(t)
	d.write("app.log", "first")
	f := d.follower(d.cursorAfter("*.log"), "*.log")
	d.rename("app.log", "archive")
	restore := d.blockResume("archive")
	pass := func(retry bool) (string, string) {
		t.Helper()
		var message, cursor string
		_, more, err := f.pass(func(e Event) error {
			if e.Kind == Problem && e.Path == d.path("app.log") && e.File == 0 && message == "" {
				message = e.Message
			} else if e.Kind == Cursor {
				cursor = e.Cursor
			} else if e.Kind != Found {
				t.Fatalf("unexpected event %+v", e)
			}
			return nil
		}, retry, nil)
		if err != nil || more || message == "" {
			t.Fatalf("want a path error, got %q, more %v, error %v", message, more, err)
		}
		return message, cursor
	}
	denied, _ := pass(true)
	d.write("app.log", "")
	final, cursor := pass(retry)
	if final == denied {
		t.Fatalf("abandonment repeated the temporary error %q", denied)
	}
	if got := cursorPositions(t, cursor); len(got) != 1 || got[0].Offset != 0 || got[0].Path != d.path("app.log") {
		t.Fatalf("want only the replacement in the cursor, got %v", got)
	}
	restore()
	d.append("app.log", "new")
	d.expect(f, `data 1 @0 "new"`)
}

// A busy log must neither cause a retry on every pass nor starve retries.
// The name seen between polls still belongs in the cursor.
func TestPendingResumeWaitsForPollDuringBusyPasses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newLogDir(t)
		d.write("app.log", "first")
		saved := d.cursorAfter("*.log")
		f := d.follower(saved, "*.log")
		restore := d.blockResume("app.log")
		d.write("busy.log", strings.Repeat("x", 2*passBudget+1))
		events := &kinds{}
		var recovered string
		const interval = 250 * time.Millisecond
		emit := func(e Event) error {
			events.emit(e)
			if e.Kind == Data && e.File == 3 {
				recovered += string(e.Data)
			}
			if e.Kind != Cursor {
				return nil
			}
			switch events.count(Cursor) {
			case 1:
				restore()
				d.rename("app.log", "a.log")
				d.write("app.log", "new")
			case 2:
				want := cursorPositions(t, saved)[0]
				want.Path = d.path("a.log")
				if got := cursorPositions(t, e.Cursor); events.count(Found) != 2 || !slices.Contains(got, want) {
					t.Fatalf("want a.log pending between polls, got %v, events %v", got, events.list)
				}
				d.rename("a.log", "archive")
				d.append("archive", "tail")
				time.Sleep(interval)
			}
			return nil
		}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		if err := f.Run(ctx, RunOptions{Once: true, Interval: interval}, emit, noFlush); err != nil {
			t.Fatal(err)
		}
		if recovered != "tail" || events.count(Problem) != 1 || events.count(Cursor) != 3 {
			t.Fatalf("want only tail in the third batch for a.log, got %q, events %v", recovered, events.list)
		}
	})
}

func TestPendingRenameAlonePublishesCursor(t *testing.T) {
	d := newLogDir(t)
	d.write("app.log", "first")
	saved := d.cursorAfter("*.log")
	f := d.follower(saved, "*.log")
	restore := d.blockResume("app.log")
	d.expect(f, "error app.log")
	restore()
	d.rename("app.log", "a.log")
	restore = d.blockResume("a.log")
	defer restore()

	var cursor string
	progress, more, err := f.Pass(func(e Event) error {
		if e.Kind != Cursor || cursor != "" {
			t.Fatalf("want only a cursor, got %+v", e)
		}
		cursor = e.Cursor
		return nil
	})
	if err != nil || !progress || more || cursor == "" {
		t.Fatalf("want a cursor after rename, progress %v, more %v, error %v", progress, more, err)
	}
	want := cursorPositions(t, saved)
	want[0].Path = d.path("a.log")
	if got := cursorPositions(t, cursor); !slices.Equal(got, want) {
		t.Fatalf("positions %v, want %v", got, want)
	}
	if progress, more, err := f.Pass(func(Event) error { return nil }); progress || more || err != nil {
		t.Fatalf("unchanged name: progress %v, more %v, error %v", progress, more, err)
	}
}

func TestPendingResumeKeepsMatchingAliases(t *testing.T) {
	d := newLogDir(t)
	d.write("app.log", "first")
	f := d.follower(d.cursorAfter("*.log"), "*.log")
	d.rename("app.log", "a.log")
	if err := os.Link(d.path("a.log"), d.path("b.log")); err != nil {
		t.Skipf("hard links cannot be made here: %v", err)
	}
	d.append("a.log", "tail")
	restore := d.blockResume("a.log")
	d.write("app.log", "new")
	d.expect(f, "error app.log", "found 1 app.log@0", `data 1 @0 "new"`)
	d.expect(f)
	restore()
	d.expect(f, "found 2 a.log@5", `data 2 @5 "tail"`)
	d.expect(f)
}

// After seeing a.log, the replacement at app.log no longer determines
// whether to drain the unreadable file. Its last matching name is vacant.
func TestPendingResumeGapAfterMatchingRename(t *testing.T) {
	d := newLogDir(t)
	d.write("app.log", "first")
	f := d.follower(d.cursorAfter("*.log"), "*.log")
	d.rename("app.log", "a.log")
	restore := d.blockResume("a.log")
	d.write("app.log", "new")
	d.expect(f, "error app.log", "found 1 app.log@0", `data 1 @0 "new"`)
	reconnected := d.follower(f.Cursor(), "*.log")

	restore()
	d.rename("a.log", "archive")
	restore = d.blockResume("archive")
	d.expect(f)
	d.expect(reconnected, "error a.log", "found 1 app.log@3")
	restore()
	d.append("archive", "tail")
	for _, reader := range []*Follower{f, reconnected} {
		d.expect(reader, "found 2 a.log@5", `data 2 @5 "tail"`)
	}
}

func TestPendingResumeRechecksContent(t *testing.T) {
	for _, tc := range []struct {
		content string
		want    []string
	}{
		{"x", []string{"found 1 app@5", "truncated 1", `data 1 @0 "x"`}},
		{"second", []string{"lost app@5", "found 1 app@0", `data 1 @0 "second"`}},
	} {
		t.Run(tc.content, func(t *testing.T) {
			d := newLogDir(t)
			d.write("app", "first")
			f := d.follower(d.cursorAfter("app"), "app")
			restore := d.blockResume("app")
			d.expect(f, "error app")
			restore()
			d.write("app", tc.content)
			d.expect(f, tc.want...)
		})
	}
}

func TestPendingResumeReservesSlot(t *testing.T) {
	d := newLogDir(t)
	d.write("app", "first")
	saved := d.cursorAfter("*")
	restore := d.blockResume("app")
	for i := range MaxFiles {
		d.write(fmt.Sprintf("%04d", i), "")
	}
	f := d.follower(saved, "*")
	events := &kinds{}
	if _, _, err := f.Pass(events.emit); err != nil {
		t.Fatal(err)
	}
	got := cursorPositions(t, f.Cursor())
	if len(got) != MaxFiles || !slices.Contains(got, cursorPositions(t, saved)[0]) || events.count(Found) != MaxFiles-1 || events.count(Problem) != 2 {
		t.Fatalf("positions %d, found %d, problems %d", len(got), events.count(Found), events.count(Problem))
	}
	d.expect(f)
	restore()
	d.expect(f, fmt.Sprintf("found %d app@5", MaxFiles))
}
