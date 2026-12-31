package follow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

func fullLogs(t *testing.T) *logDir {
	t.Helper()
	d := newLogDir(t)
	for i := range MaxFiles {
		d.write(fmt.Sprintf("%03d.log", i), "old")
	}
	return d
}

func (d *logDir) resumeLogs() *Follower {
	return d.follower(d.cursorAfter("*.log"), "*.log")
}

func (d *logDir) rotate(name, content string) {
	d.t.Helper()
	d.rename(name, name+".old")
	d.write(name, content)
}

type collection struct {
	data           map[int][]byte
	groups         [][]position
	warnings       []int // Group numbers of capacity warnings.
	failures       []string
	found, rotated int
}

func collectAtCapacity(t *testing.T, f *Follower, onEvent func(Event)) collection {
	t.Helper()
	got := collection{data: make(map[int][]byte)}
	offsets := make(map[int]int64)
	emit := func(e Event) error {
		if onEvent != nil {
			onEvent(e)
		}
		switch e.Kind {
		case Found:
			got.found++
			offsets[e.File] = e.Offset
		case Data:
			if at, ok := offsets[e.File]; !ok || e.Offset != at {
				t.Fatalf("file %d data at %d, expected a found file at %d", e.File, e.Offset, at)
			}
			got.data[e.File] = append(got.data[e.File], e.Data...)
			offsets[e.File] += int64(len(e.Data))
		case Rotated:
			got.rotated++
			delete(offsets, e.File)
		case Problem:
			if e.Path == "" {
				got.warnings = append(got.warnings, len(got.groups)+1)
			} else {
				got.failures = append(got.failures, e.Path)
			}
		case Cursor:
			got.groups = append(got.groups, cursorPositions(t, e.Cursor))
		default:
			t.Fatalf("unexpected %s for file %d", e.Kind, e.File)
		}
		return nil
	}
	if err := f.Run(t.Context(), RunOptions{Once: true}, emit, noFlush); err != nil {
		t.Fatal(err)
	}
	return got
}

func (got collection) check(t *testing.T, groups int, warnings ...int) {
	t.Helper()
	if len(got.groups) != groups || !slices.Equal(got.warnings, warnings) || len(got.failures) != 0 {
		t.Fatalf("got %d groups, warnings in %v, errors for %v; want %d groups, warnings in %v", len(got.groups), got.warnings, got.failures, groups, warnings)
	}
}

func TestOnceAtCapacityDrainsAndCollectsReplacements(t *testing.T) {
	d := fullLogs(t)
	f := d.resumeLogs()
	d.append("000.log", "tail")
	large := strings.Repeat("x", 2*passBudget) + "end"
	d.rotate("000.log", large)
	d.rotate("001.log", "other")
	got := collectAtCapacity(t, f, nil)
	got.check(t, 4)
	if got.rotated != 2 || got.found != MaxFiles+2 || len(got.data) != 3 ||
		string(got.data[1]) != "tail" || string(got.data[MaxFiles+1]) != large || string(got.data[MaxFiles+2]) != "other" {
		t.Fatalf("rotated %d, found %d, data for %d files; want old tail and both complete replacements", got.rotated, got.found, len(got.data))
	}
	for _, group := range got.groups {
		if len(group) != MaxFiles {
			t.Fatalf("cursor has %d positions", len(group))
		}
	}
}

func TestOnceAtCapacityWarnsBeforeCommittingLongDrain(t *testing.T) {
	d := fullLogs(t)
	f := d.resumeLogs()
	tail := strings.Repeat("t", 2*passBudget) + "end"
	d.append("000.log", tail)
	d.rotate("000.log", "new")
	got := collectAtCapacity(t, f, nil)
	got.check(t, 4, 1)
	if got.rotated != 1 || len(got.data) != 2 || string(got.data[1]) != tail || string(got.data[MaxFiles+1]) != "new" {
		t.Fatal("expected the entire old tail and replacement")
	}
}

func TestOnceAtCapacityTracksObservedIdentity(t *testing.T) {
	for _, mode := range []string{"vanished", "swapped", "surviving alias", "both aliases"} {
		t.Run(mode, func(t *testing.T) {
			d := fullLogs(t)
			f := d.resumeLogs()
			d.rotate("000.log", "observed")
			alias := mode == "surviving alias" || mode == "both aliases"
			if alias {
				if err := os.Link(d.path("000.log"), d.path("alias.log")); err != nil {
					t.Skipf("hard links unavailable: %v", err)
				}
			}
			got := collectAtCapacity(t, f, func(e Event) {
				if e.Kind == Rotated && mode != "both aliases" {
					// Keep the observed file alive so the next file cannot reuse its identity.
					d.rename("000.log", "away")
					if mode == "swapped" {
						d.write("000.log", "other")
					}
				}
			})
			if !alias {
				got.check(t, 1, 1)
				return
			}
			got.check(t, 2)
			if got.found != MaxFiles+1 || len(got.data) != 1 || string(got.data[MaxFiles+1]) != "observed" {
				t.Fatal("expected the observed identity exactly once")
			}
		})
	}
}

func TestOnceAtCapacityBoundsEmptyRotations(t *testing.T) {
	d := fullLogs(t)
	f := d.resumeLogs()
	d.rotate("000.log", "")
	cursors := 0
	got := collectAtCapacity(t, f, func(e Event) {
		if e.Kind == Cursor {
			cursors++
			if cursors > 2 {
				t.Fatal("rotation alone extended the run again")
			}
			d.rename("000.log", fmt.Sprintf("away%d", cursors))
			d.write("000.log", "")
		}
	})
	got.check(t, 2, 2)
	if got.rotated != 2 || len(got.groups[1]) != MaxFiles-1 {
		t.Fatal("expected a second drain without another admission")
	}
}

func TestOnceAtCapacityKeepsPendingSlot(t *testing.T) {
	d := fullLogs(t)
	f := d.resumeLogs()
	restore := d.blockResume("001.log")
	defer restore()
	d.rotate("000.log", "new")
	d.write("extra.log", "overflow")
	got := collectAtCapacity(t, f, nil)
	if !slices.Equal(got.failures, []string{d.path("001.log")}) || !slices.Equal(got.warnings, []int{1}) ||
		len(f.pending) != 1 || len(f.files) != MaxFiles-1 || string(got.data[MaxFiles]) != "new" {
		t.Fatalf("pending %d, open %d, errors %v, warnings %v", len(f.pending), len(f.files), got.failures, got.warnings)
	}
}

func TestOnceAtCapacityReusesFailedDrainSlot(t *testing.T) {
	d := fullLogs(t)
	f := d.resumeLogs()
	d.rotate("000.log", "new")
	got := collectAtCapacity(t, f, func(e Event) {
		if e.Kind == Found && e.File == 1 {
			if err := f.files[0].file.Close(); err != nil {
				t.Fatal(err)
			}
		}
	})
	if !slices.Equal(got.failures, []string{d.path("000.log")}) ||
		len(got.warnings) != 0 || string(got.data[MaxFiles+1]) != "new" {
		t.Fatalf("expected only the failed read and replacement, got errors %v, warnings %v", got.failures, got.warnings)
	}
}

func TestOnceAtCapacityChecksCancellationBeforeExtraPass(t *testing.T) {
	d := fullLogs(t)
	f := d.resumeLogs()
	d.rotate("000.log", "new")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err := f.Run(ctx, RunOptions{Once: true}, func(e Event) error {
		if e.Kind == Cursor {
			cancel()
		}
		if e.Kind == Data {
			t.Fatal("continued after cancellation")
		}
		return nil
	}, noFlush)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want cancellation", err)
	}
}

func TestOnceAtCapacityResumesHardLinks(t *testing.T) {
	d := fullLogs(t)
	if err := os.Link(d.path("000.log"), d.path("alias.log")); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}
	f := d.resumeLogs()
	d.append("alias.log", "tail")
	got := collectAtCapacity(t, f, nil)
	got.check(t, 1)
	if got.found != MaxFiles || len(got.data) != 1 || string(got.data[1]) != "tail" {
		t.Fatal("expected one resumed tail for both names")
	}
}

// With a spare slot the replacement can make progress before a long drain ends.
func TestOnceInterleavesReplacementWithDrain(t *testing.T) {
	d := newLogDir(t)
	d.write("app.log", "old")
	f := d.resumeLogs()
	tail := strings.Repeat("x", passBudget) + "end"
	d.append("app.log", tail)
	d.rotate("app.log", "new")
	var order []int
	got := collectAtCapacity(t, f, func(e Event) {
		if e.Kind == Data {
			order = append(order, e.File)
		}
	})
	got.check(t, 2)
	if !slices.Equal(slices.Compact(order), []int{1, 2, 1}) || string(got.data[1]) != tail || string(got.data[2]) != "new" {
		t.Fatal("expected the replacement between chunks of the old file")
	}
}

func TestOnceAtCapacityWarnsOnceForOverflow(t *testing.T) {
	d := fullLogs(t)
	f := d.resumeLogs()
	d.append("000.log", strings.Repeat("x", passBudget)+"end")
	d.write("extra.log", "overflow")
	got := collectAtCapacity(t, f, nil)
	got.check(t, 2, 1)
	if got.found != MaxFiles || len(got.data) != 1 {
		t.Fatal("followed more than the limit")
	}
}

func TestOnceAtCapacityKeepsSurvivingReplacement(t *testing.T) {
	d := fullLogs(t)
	f := d.resumeLogs()
	d.rotate("000.log", "gone")
	d.rotate("001.log", "survivor")
	got := collectAtCapacity(t, f, func(e Event) {
		if e.Kind == Rotated && e.File == 1 {
			d.rename("000.log", "away")
		}
	})
	got.check(t, 2, 1)
	if !slices.ContainsFunc(got.groups[0], func(p position) bool {
		return p.Path == d.path("001.log") && p.Offset == 0
	}) || len(got.data) != 1 || string(got.data[MaxFiles+1]) != "survivor" {
		t.Fatal("expected the surviving replacement in the first cursor and its data in the second group")
	}
}

func TestOnceAtCapacityBudgetPassPreservesExtraPass(t *testing.T) {
	d := fullLogs(t)
	f := d.resumeLogs()
	// Only the first slot frees up before the budget runs out. Reading
	// its replacement on the next pass must leave a pass for the second.
	d.rotate("000.log", "first")
	d.append("001.log", strings.Repeat("x", passBudget))
	d.rotate("002.log", "second")
	got := collectAtCapacity(t, f, nil)
	got.check(t, 3, 1)
	if len(got.groups[0]) != MaxFiles || string(got.data[MaxFiles+1]) != "first" || string(got.data[MaxFiles+2]) != "second" {
		t.Fatal("expected both replacements across the budget boundary")
	}
}
