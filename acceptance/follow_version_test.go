//go:build !acceptance_bundle

package acceptance

import (
	"maps"
	"os"
	"path/filepath"
	"testing"
)

// Keep the physical logs across idle restarts. Copying their bytes into
// fixtures would change their identities and exercise lost files instead.
func TestFollowAcrossBuilds(t *testing.T) {
	covers(t, "LOG-2", "LOG-3", "LOG-4", "OPS-2", "ADR 0033", "ADR 0013")
	t.Parallel()
	other := buildVersion(t, "1.7.0")
	for _, start := range []string{"beginning", "end"} {
		t.Run(start, func(t *testing.T) {
			config := inConfigDir(t.TempDir())
			dir := t.TempDir()
			app := filepath.Join(dir, "app.log")
			paths := []string{filepath.Join(dir, "*.log")}
			writeLocal(t, app, "one\n")
			writeLocal(t, filepath.Join(dir, "quiet.log"), "quiet\n")

			a := startAgent(t, config)
			var cursor string
			if start == "end" {
				cursor = endCursor(t, a, paths, "found 1 app.log 4", "found 2 quiet.log 6")
			} else {
				first := collectOnce(t, a, paths, "")
				first.requireEvents("found 1 app.log 0", "found 2 quiet.log 0")
				if !maps.Equal(first.data, map[int]string{1: "one\n", 2: "quiet\n"}) {
					t.Fatalf("initial delivery: %#v", first.data)
				}
				cursor = first.cursor
			}
			a.Stop()

			appendLocal(t, app, "two\n")
			b := startBinary(t, other, nil, nil, config)
			next := collectOnce(t, b, paths, cursor)
			next.requireEvents("found 1 app.log 4", "found 2 quiet.log 6")
			if !maps.Equal(next.data, map[int]string{1: "two\n"}) {
				t.Fatalf("after upgrade: %#v", next.data)
			}
			b.Stop()

			appendLocal(t, app, "tail\n")
			if err := os.Rename(app, filepath.Join(dir, "app.1")); err != nil {
				t.Fatal(err)
			}
			writeLocal(t, app, "new\n")
			back := startAgent(t, config)
			last := collectOnce(t, back, paths, next.cursor)
			last.requireEvents("found 1 app.log 8", "found 2 quiet.log 6", "found 3 app.log 0", "rotated 1 13")
			if !maps.Equal(last.data, map[int]string{1: "tail\n", 3: "new\n"}) {
				t.Fatalf("after rollback: %#v", last.data)
			}
			again := collectOnce(t, back, paths, last.cursor)
			again.requireEvents("found 1 quiet.log 6", "found 2 app.log 4")
			if len(again.data) != 0 {
				t.Fatalf("without another append: %#v", again.data)
			}
		})
	}
}
