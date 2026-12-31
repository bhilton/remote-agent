package follow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

type counters struct {
	opens, ids, dirs, globs               int
	problems, lost, found, bytes, cursors int
}

var counts counters

// Only the single foreground goroutine of this probe runs follower code.
func observed[T any](count *int, call func(string) (T, error)) func(string) (T, error) {
	*count++
	return call
}

func collect(e Event) error {
	switch e.Kind {
	case Data:
		counts.bytes += len(e.Data)
	case Problem:
		counts.problems++
	case Lost:
		counts.lost++
	case Found:
		counts.found++
	case Cursor:
		counts.cursors++
	}
	return nil
}

func measure(t *testing.T, scenario, phase string, n int, prepare func() *Follower, execute func(*Follower)) {
	counts = counters{}
	var f *Follower
	var times []time.Duration
	for range n {
		f = prepare()
		start := time.Now()
		execute(f)
		times = append(times, time.Since(start))
	}
	slices.Sort(times)
	positions, err := decodeCursor(f.Cursor())
	if err != nil {
		t.Fatal(err)
	}
	fmt.Printf("MEASURE %s %s %s n=%d median_ms=%.3f min_ms=%.3f max_ms=%.3f opens=%d ids=%d dirs=%d globs=%d held=%d positions=%d problems=%d lost=%d found=%d bytes=%d cursors=%d\n", os.Getenv("PROBE_REV"), scenario, phase, n, float64(times[n/2]+times[(n-1)/2])/2e6, float64(times[0])/1e6, float64(times[n-1])/1e6, counts.opens, counts.ids, counts.dirs, counts.globs, len(f.files), len(positions), counts.problems, counts.lost, counts.found, counts.bytes, counts.cursors)
}

// TestTemporaryComparison times reconnect and subsequent passes on real files.
func TestTemporaryComparison(t *testing.T) {
	for _, scenario := range []string{"healthy", "denied", "hot", "gap", "gap-denied"} {
		t.Run(scenario, func(t *testing.T) {
			d := newLogDir(t)
			var names []string
			for i := range MaxFiles {
				name := fmt.Sprintf("%03d.log", i)
				names = append(names, name)
				d.write(name, "seen")
			}
			seed := d.follower("", "*.log")
			pass := func(f *Follower) {
				if _, _, err := f.Pass(collect); err != nil {
					t.Fatal(err)
				}
			}
			pass(seed)
			if len(seed.files) != MaxFiles {
				t.Fatal(len(seed.files))
			}
			cursor := seed.Cursor()
			seed.Close()
			var unblock []func()
			for i, name := range names {
				if scenario == "hot" && i == 0 {
					d.append(name, strings.Repeat("x", 11*passBudget))
					continue
				}
				d.append(name, "+")
				if strings.HasPrefix(scenario, "gap") {
					d.rename(name, name+".old")
					name += ".old"
				}
				if strings.HasSuffix(scenario, "denied") || scenario == "hot" {
					release := blockRead(t, d.path(name))
					t.Cleanup(release)
					unblock = append(unblock, release)
				}
			}
			var f *Follower
			fresh := func() *Follower {
				if f != nil {
					f.Close()
				}
				f = d.follower(cursor, "*.log")
				return f
			}
			same := func() *Follower { return f }
			measure(t, scenario, "resume", 3, fresh, pass)
			measure(t, scenario, "steady", 10, same, pass)
			if scenario == "hot" {
				f.Close()
				d.append(names[0], strings.Repeat("x", 21*passBudget))
				measure(t, scenario, "run32", 1, fresh, func(f *Follower) {
					ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
					defer cancel()
					err := f.Run(ctx, RunOptions{Interval: 250 * time.Millisecond, KeepAlive: time.Minute}, collect, func() error {
						if counts.cursors == 32 {
							cancel()
						}
						return nil
					})
					if !errors.Is(err, context.Canceled) || counts.bytes != 32*passBudget {
						t.Fatalf("run %v, bytes %d", err, counts.bytes)
					}
				})
			}
			if len(unblock) > 0 {
				for _, release := range unblock {
					release()
				}
				measure(t, scenario, "release", 1, same, pass)
			}
		})
	}
}
