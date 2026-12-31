package follow

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

type effort struct {
	passes, globs, opens, ids, dirs                     int
	problems, bytes, positions, rotated, found, cursors int
}

var counts effort

// The probe runs a single follower at a time on the test goroutine.
func observed[T any](count *int, call func(string) (T, error)) func(string) (T, error) {
	*count++
	return call
}

func sample(t *testing.T, f *Follower) time.Duration {
	defer f.Close()
	counts = effort{}
	var last Event
	emit := func(e Event) error {
		last = e
		switch e.Kind {
		case Found:
			counts.found++
		case Rotated:
			counts.rotated++
		case Problem:
			if e.Path != limitKey {
				t.Fatal(e.Message)
			}
			counts.problems++
		case Data:
			counts.bytes += len(e.Data)
		case Cursor:
			counts.cursors++
		default:
			t.Fatalf("unexpected event %q", e.Kind)
		}
		return nil
	}
	start := time.Now()
	err := f.Run(t.Context(), RunOptions{Once: true, Interval: 250 * time.Millisecond}, emit, func() error { return nil })
	elapsed := time.Since(start)
	if err != nil || last.Kind != Cursor || counts.passes == 0 {
		t.Fatalf("run %v last %q counts %+v", err, last.Kind, counts)
	}
	positions, err := decodeCursor(last.Cursor)
	if err != nil {
		t.Fatal(err)
	}
	counts.positions = len(positions)
	return elapsed
}

// TestTemporaryComparison measures one-shot reconnects against a fixed directory.
func TestTemporaryComparison(t *testing.T) {
	for _, scenario := range []string{"one", "full", "rotation", "overflow", "multi"} {
		t.Run(scenario, func(t *testing.T) {
			d := newLogDir(t)
			n := MaxFiles
			if scenario == "one" {
				n = 1
			}
			for i := range n {
				d.write(fmt.Sprintf("%03d.log", i), "seen")
			}
			seed := d.follower("", "*.log")
			d.pass(seed)
			if len(seed.files) != n {
				t.Fatal(len(seed.files))
			}
			cursor := seed.Cursor()
			seed.Close()
			switch scenario {
			case "rotation", "multi":
				d.rename("000.log", "000.archive")
				if scenario == "multi" {
					d.append("000.archive", strings.Repeat("x", 2*passBudget+1))
				}
				d.write("000.log", "replacement")
			case "overflow":
				d.write("256.log", "replacement")
			}
			var times [7]time.Duration
			var first effort
			for i := range times {
				times[i] = sample(t, d.follower(cursor, "*.log"))
				if i == 0 {
					first = counts
				} else if counts != first {
					t.Fatalf("inconsistent counts %+v vs %+v", counts, first)
				}
			}
			slices.Sort(times[:])
			fmt.Printf("MEASURE %s %s n=%d median_ms=%.3f min_ms=%.3f max_ms=%.3f %+v\n", os.Getenv("PROBE_REV"), scenario, len(times), float64(times[3])/1e6, float64(times[0])/1e6, float64(times[6])/1e6, counts)
		})
	}
}
