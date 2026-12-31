package acceptance

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bhilton/remote-agent/client"
)

// A one-shot collection must use the slot freed by the old file before
// committing a cursor. The connection could break before the next batch.
func TestFollowOnceAtCapacity(t *testing.T) {
	covers(t, "LOG-2", "LOG-3", "LOG-4", "ADR 0033")
	t.Parallel()
	bothModes(t, func(t *testing.T, mode agentMode) {
		agent := mode.start(t)
		dir := t.TempDir()
		paths := []string{filepath.Join(dir, "*.log")}
		for i := range 256 {
			writeLocal(t, filepath.Join(dir, fmt.Sprintf("%03d.log", i)), "old")
		}
		saved := collectOnce(t, agent, paths, "")
		if len(saved.data) != 256 {
			t.Fatalf("seeded %d files, want 256", len(saved.data))
		}
		path := filepath.Join(dir, "000.log")
		if err := os.Rename(path, path+".1"); err != nil {
			t.Fatal(err)
		}
		writeLocal(t, path, "hello world")
		got := follow(t, agent, client.FollowOptions{Paths: paths, Cursor: saved.cursor, Once: true})
		if err := got.read(); err != nil {
			t.Fatal(err)
		}
		for _, event := range got.events {
			if strings.HasPrefix(event, "error ") {
				t.Fatalf("avoidable error after rotation: %s", event)
			}
		}
		if !slices.Contains(got.events, "found 257 000.log 0") {
			t.Fatal("first cursor did not include the replacement at zero")
		}
		first := got.cursor
		got.untilData(257, "hello world")
		if err := got.read(); !errors.Is(err, io.EOF) {
			t.Fatalf("one-shot end: %v", err)
		}
		if len(got.data) != 1 {
			t.Fatalf("unexpected replay: %v", got.data)
		}
		// Hide the replacement from discovery. Only a position in the
		// first cursor can recover it under its new name.
		if err := os.Rename(path, path+".2"); err != nil {
			t.Fatal(err)
		}
		reconnected := collectOnce(t, agent, paths, first)
		if len(reconnected.data) != 1 {
			t.Fatalf("resumed from first cursor: %v", reconnected.data)
		}
		for number, data := range reconnected.data {
			if data != "hello world" || !slices.Contains(reconnected.events, fmt.Sprintf("found %d 000.log 0", number)) {
				t.Fatalf("resumed file %d delivered %q", number, data)
			}
		}
	})
}
