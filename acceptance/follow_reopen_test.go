package acceptance

import (
	"errors"
	"io"
	"path/filepath"
	"testing"

	"github.com/bhilton/remote-agent/client"
)

// A temporary failure on one file must not force a choice between replaying
// its history and replaying the healthy file's progress after a restart.
func TestFollowRetainsUnreadablePosition(t *testing.T) {
	covers(t, "LOG-3", "LOG-4", "ADR 0033")
	t.Parallel()
	bothModes(t, func(t *testing.T, mode agentMode) {
		dir := t.TempDir()
		a, b := filepath.Join(dir, "a.log"), filepath.Join(dir, "b.log")
		writeLocal(t, a, "first")
		writeLocal(t, b, "base")
		paths := []string{a, b}
		first := mode.start(t)
		saved := collectOnce(t, first, paths, "")
		first.Stop() // Release all read handles before denying new opens on Windows.
		restore := denyLogReads(t, a)
		appendLocal(t, b, "more")
		agent := mode.start(t)
		denied := follow(t, agent, client.FollowOptions{Paths: paths, Cursor: saved.cursor, Once: true})
		batch, err := denied.stream.Next()
		if err != nil {
			t.Fatal(err)
		}
		problems := 0
		for _, event := range batch.Events {
			if event.Event == client.FollowError && event.File == 0 && event.Path == a && event.Message != "" {
				problems++
			} else {
				denied.take(event)
			}
		}
		denied.requireEvents("found 1 b.log 4")
		if problems != 1 || denied.data[1] != "more" || batch.Cursor == "" {
			t.Fatalf("want a path error, healthy append and cursor, got %+v", batch)
		}
		if err := denied.read(); !errors.Is(err, io.EOF) {
			t.Fatalf("one-shot end: %v", err)
		}
		denied.close()
		agent.Stop()
		restarted := mode.start(t)
		live := follow(t, restarted, client.FollowOptions{Paths: paths, Cursor: batch.Cursor})
		if err := live.read(); err != nil {
			t.Fatal(err)
		}
		if len(live.events) != 2 || live.events[1] != "found 1 b.log 8" || len(live.data) != 0 {
			t.Fatalf("after restart: %v %v", live.events, live.data)
		}
		appendLocal(t, a, "tail")
		restore()
		live.untilData(2, "tail")
		if len(live.events) != 3 || live.events[2] != "found 2 a.log 5" || live.data[1] != "" {
			t.Errorf("recovered: %v %v", live.events, live.data)
		}
	})
}
