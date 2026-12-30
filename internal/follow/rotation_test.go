package follow

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// Stop with an unread tail on file 1 and a replacement already found.
// The usual logDir.pass would drain the original before the next rename.
func (d *logDir) pendingRotation() *Follower {
	d.t.Helper()
	d.write("a.log", "first")
	f := d.follower("", "*.log")
	d.expect(f, "found 1 a.log@0", `data 1 @0 "first"`)
	d.rename("a.log", "old.tmp")
	d.append("old.tmp", strings.Repeat("x", passBudget)+"tail")
	d.write("a.log", "")
	var cursor string
	_, more, err := f.Pass(func(e Event) error {
		if e.Kind == Cursor {
			cursor = e.Cursor
		}
		return nil
	})
	if err != nil || !more {
		d.t.Fatalf("draining pass: more %v, error %v", more, err)
	}
	positions, err := decodeCursor(cursor)
	if err != nil || len(positions) != 2 || positions[0].Offset != passBudget+5 || positions[1].Offset != 0 {
		d.t.Fatalf("pending rotation positions: %v, error %v", positions, err)
	}
	return f
}

func TestRotationCancelledWhenFileMatchesAgain(t *testing.T) {
	for _, name := range []string{"a.log", "b.log"} {
		t.Run(name, func(t *testing.T) {
			d := newLogDir(t)
			f := d.pendingRotation()
			renamed := "renamed 1 b.log"
			if name == "a.log" {
				d.rename("a.log", "other.log")
				renamed = "renamed 2 other.log"
			}
			d.rename("old.tmp", name)
			d.expect(f, renamed, fmt.Sprintf(`data 1 @%d "tail"`, passBudget+5))
			d.expect(f)
			d.append(name, "more")
			d.expect(f, fmt.Sprintf(`data 1 @%d "more"`, passBudget+9))

			cursor := f.Cursor()
			f.Close()
			d.append(name, "again")
			resumed := d.follower(cursor, name)
			d.expect(resumed, fmt.Sprintf("found 1 %s@%d", name, passBudget+13),
				fmt.Sprintf(`data 1 @%d "again"`, passBudget+13))
		})
	}
}

func TestReplacementLeavesDuringRotation(t *testing.T) {
	d := newLogDir(t)
	f := d.pendingRotation()
	cursor := f.Cursor()
	d.rename("a.log", "other.log")

	// Only the live follower knows the name was taken.
	tail := fmt.Sprintf(`data 1 @%d "tail"`, passBudget+5)
	d.expect(f, "renamed 2 other.log", tail, fmt.Sprintf("rotated 1@%d", passBudget+9))
	resumed := d.follower(cursor, "*.log")
	d.expect(resumed, fmt.Sprintf("found 1 a.log@%d", passBudget+5), "found 2 other.log@0", tail)
	d.append("old.tmp", "more")
	d.expect(f)
	d.expect(resumed, fmt.Sprintf(`data 1 @%d "more"`, passBudget+9))
}

func TestResumeTwoPositionsAtOneName(t *testing.T) {
	for _, first := range []string{"original", "replacement"} {
		t.Run(first, func(t *testing.T) {
			d := newLogDir(t)
			f := d.pendingRotation()
			positions, err := decodeCursor(f.Cursor())
			if err != nil {
				t.Fatal(err)
			}
			f.Close()
			d.append("a.log", "new")

			old, replacement := 1, 2
			if first == "replacement" {
				slices.Reverse(positions)
				old, replacement = 2, 1
			}
			resumed := d.follower(encodeCursor(positions), "*.log")
			got := d.pass(resumed)
			want := []string{
				fmt.Sprintf("found %d a.log@%d", old, passBudget+5),
				fmt.Sprintf(`data %d @%d "tail"`, old, passBudget+5),
				fmt.Sprintf("rotated %d@%d", old, passBudget+9),
				fmt.Sprintf("found %d a.log@0", replacement),
				fmt.Sprintf(`data %d @0 "new"`, replacement),
			}
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Fatalf("got %v, want %v", got, want)
			}
			d.expect(resumed)
			d.expect(d.follower(resumed.Cursor(), "*.log"), "found 1 a.log@3")
		})
	}
}

func TestOriginalReturnsDuringResume(t *testing.T) {
	d := newLogDir(t)
	d.write("a.log", "one")
	d.write("b.log", "two")
	cursor := d.cursorAfter("*.log")
	d.rename("b.log", "old.tmp")
	d.write("b.log", "replacement")

	f := d.follower(cursor, "*.log")
	var found []string
	_, more, err := f.Pass(func(e Event) error {
		switch e.Kind {
		case Found:
			found = append(found, e.Path)
			if e.Offset != 3 {
				t.Fatalf("resumed %s at %d, want 3", e.Path, e.Offset)
			}
			if e.Path == d.path("a.log") {
				// Matching saw the replacement, but resume will open the original.
				d.rename("b.log", "replacement.tmp")
				d.rename("old.tmp", "b.log")
			}
		case Cursor:
		default:
			t.Errorf("unexpected %s for file %d", e.Kind, e.File)
		}
		return nil
	})
	if err != nil || more || !slices.Equal(found, []string{d.path("a.log"), d.path("b.log")}) {
		t.Fatalf("resumed files %v, more %v, error %v", found, more, err)
	}
	d.expect(f)
}
