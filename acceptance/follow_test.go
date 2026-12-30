package acceptance

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/bhilton/remote-agent/client"
)

// One request follows every file that matches its patterns: the files that
// are there, the files that appear later, and nothing else.
func TestFollowDeliversTheFilesThatMatch(t *testing.T) {
	covers(t, "LOG-2", "LOG-4", "ADR 0033")
	t.Parallel()
	agent := startAgent(t)
	dir := t.TempDir()
	writeLocal(t, filepath.Join(dir, "a.log"), "a1\n")
	writeLocal(t, filepath.Join(dir, "notes.txt"), "not a log\n")
	late := filepath.Join(dir, "late")

	// The second pattern names a directory that does not exist yet.
	f := follow(t, agent, client.FollowOptions{Paths: []string{filepath.Join(dir, "*.log"), filepath.Join(late, "result-?.json")}})
	f.untilData(1, "a1\n")

	writeLocal(t, filepath.Join(dir, "b.log"), "b1\n")
	appendLocal(t, filepath.Join(dir, "a.log"), "a2\n")
	f.untilData(1, "a1\na2\n")
	f.untilData(2, "b1\n")

	if err := os.Mkdir(late, 0o700); err != nil {
		t.Fatal(err)
	}
	writeLocal(t, filepath.Join(late, "result-1.json"), "{}")
	writeLocal(t, filepath.Join(late, "result-10.json"), "no match")
	f.untilData(3, "{}")
	// Bytes of any value pass unchanged, and a file can grow by more than
	// one frame holds.
	var binary strings.Builder
	for i := range 200_000 {
		binary.WriteByte(byte(i % 256))
	}
	appendLocal(t, filepath.Join(dir, "b.log"), binary.String())
	f.untilData(2, "b1\n"+binary.String())

	f.requireEvents("found 1 a.log 0", "found 2 b.log 0", "found 3 result-1.json 0")
}

// A program rotates its log while the agent follows it: it closes the file,
// renames it and starts a new one under the old name. The agent holds the
// file open at that moment, and on Windows the rename works only because of
// how the agent holds it. The old file is delivered to its end, whether or
// not its new name matches a pattern, and the new file from its start.
func TestFollowSurvivesRotationByAProgram(t *testing.T) {
	covers(t, "LOG-4", "LOG-2", "ADR 0033")
	t.Parallel()
	bothModes(t, followSurvivesRotationByAProgram)
}

func followSurvivesRotationByAProgram(t *testing.T, mode agentMode) {
	agent := mode.start(t)
	dir := t.TempDir()
	log, rotated := filepath.Join(dir, "app.log"), filepath.Join(dir, "app.log.1")
	written, rotate, finish := filepath.Join(dir, "written"), newGate(t), newGate(t)
	started := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: steps(
		"hold:"+log, `put:one\n`, "mark:"+written, "await:"+rotate.path,
		`put:two\n`, "release:", "move:"+log+">"+rotated, "hold:"+log, `put:three\n`,
		"await:"+finish.path, `put:four\n`,
	)})
	awaitFile(t, written)

	byName := follow(t, agent, client.FollowOptions{Paths: []string{log}})
	byPattern := follow(t, agent, client.FollowOptions{Paths: []string{log + "*"}})
	byName.untilData(1, "one\n")
	byPattern.untilData(1, "one\n")

	rotate.open()
	for _, f := range []*followed{byName, byPattern} {
		f.untilData(1, "one\ntwo\n")
		f.untilData(2, "three\n")
	}
	finish.open()
	requireExited(t, waitFinished(t, agent, started.ID), 0)
	for _, f := range []*followed{byName, byPattern} {
		f.untilData(2, "three\nfour\n")
		if f.data[1] != "one\ntwo\n" {
			t.Errorf("the rotated file delivered %q, want its two lines", f.data[1])
		}
	}
	// By name, the old file is finished once the new one has its name. By
	// pattern, the old file keeps being followed under its new name.
	byName.requireEvents("found 1 app.log 0", "found 2 app.log 0", "rotated 1 8")
	byPattern.requireEvents("found 1 app.log 0", "renamed 1 app.log.1", "found 2 app.log 0")
}

// A file that becomes shorter is delivered again from its start, and a file
// that is removed is delivered to its end first.
func TestFollowReportsTruncationAndRemoval(t *testing.T) {
	covers(t, "LOG-4", "ADR 0033")
	t.Parallel()
	agent := startAgent(t)
	path := filepath.Join(t.TempDir(), "state.log")
	writeLocal(t, path, "a long first content\n")

	f := follow(t, agent, client.FollowOptions{Paths: []string{path}})
	f.untilData(1, "a long first content\n")

	// The owner truncates the file and writes less than it held.
	if err := os.Truncate(path, 0); err != nil {
		t.Fatalf("truncating a file that the agent follows: %v", err)
	}
	appendLocal(t, path, "short\n")
	f.untilEvents("truncated 1")
	f.untilData(1, "a long first content\nshort\n")

	appendLocal(t, path, "last\n")
	if err := os.Remove(path); err != nil {
		t.Fatalf("removing a file that the agent follows: %v", err)
	}
	f.untilEvents("removed 1 11")
	if f.data[1] != "a long first content\nshort\nlast\n" {
		t.Errorf("delivered %q, want the last line that was written before the removal as well", f.data[1])
	}
	// The name is free again, and a new file under it is a new file.
	writeLocal(t, path, "again\n")
	f.untilData(2, "again\n")
	f.requireEvents("found 1 state.log 0", "truncated 1", "removed 1 11", "found 2 state.log 0")
}

// A file that is written anew with more than it held is as long as what was
// delivered, or longer, so its size does not show that it was emptied. The
// client is told all the same, and receives the new content from its start
// and not from where the old content ended.
func TestFollowReportsAFileThatWasRewritten(t *testing.T) {
	covers(t, "LOG-4", "ADR 0033")
	t.Parallel()
	agent := startAgent(t)
	path := filepath.Join(t.TempDir(), "state.log")
	writeLocal(t, path, "first\n")

	f := follow(t, agent, client.FollowOptions{Paths: []string{path}})
	f.untilData(1, "first\n")

	// One call empties the file and writes it, which takes far less time
	// than the agent leaves between two looks.
	writeLocal(t, path, "a second content, longer than the first\n")
	f.untilEvents("truncated 1")
	f.untilData(1, "first\na second content, longer than the first\n")
	f.requireEvents("found 1 state.log 0", "truncated 1")
}

func TestFollowResumesBeforeReplacement(t *testing.T) {
	covers(t, "LOG-3", "LOG-4", "REL-1", "ADR 0033")
	t.Parallel()
	bothModes(t, func(t *testing.T, mode agentMode) {
		agent := mode.start(t)
		path := filepath.Join(t.TempDir(), "app.log")
		paths := []string{path}
		writeLocal(t, path, "first")
		live := follow(t, agent, client.FollowOptions{Paths: paths})
		live.untilData(1, "first")
		if err := os.Rename(path, path+".1"); err != nil {
			t.Fatal(err)
		}

		// Wait for the resumed reader to observe the gap before the writer
		// appends again. A premature rotation would discard its position.
		resumed := follow(t, agent, client.FollowOptions{Paths: paths, Cursor: live.cursor})
		resumed.untilEvents("found 1 app.log 5")
		resumed.requireEvents("found 1 app.log 5")
		gap := collectOnce(t, agent, paths, resumed.cursor)
		gap.requireEvents("found 1 app.log 5")

		appendLocal(t, path+".1", "tail")
		live.untilData(1, "firsttail")
		again := collectOnce(t, agent, paths, gap.cursor)
		if again.data[1] != "tail" {
			t.Errorf("from the gap cursor got %v, want only tail", again.data)
		}
		writeLocal(t, path, "next")
		live.untilData(2, "next")
		resumed.untilData(2, "next")
		live.requireEvents("found 1 app.log 0", "found 2 app.log 0", "rotated 1 9")
		resumed.requireEvents("found 1 app.log 5", "found 2 app.log 0", "rotated 1 9")
		if resumed.data[1] != "tail" {
			t.Errorf("resumed file delivered %q, want only tail", resumed.data[1])
		}
	})
}

// A client that lost its connection goes on from its last cursor and
// receives everything after it exactly once: what was appended, and what a
// rotation did in the meantime. The agent keeps nothing, so the cursor is
// as good for another agent process on the same machine.
func TestFollowResumesFromACursor(t *testing.T) {
	covers(t, "LOG-3", "LOG-4", "REL-1", "ADR 0033")
	t.Parallel()
	bothModes(t, followResumesFromACursor)
}

func followResumesFromACursor(t *testing.T, mode agentMode) {
	agent := mode.start(t)
	dir := t.TempDir()
	app, other := filepath.Join(dir, "app.log"), filepath.Join(dir, "other.log")
	writeLocal(t, app, "one\n")
	writeLocal(t, other, "quiet\n")
	paths := []string{filepath.Join(dir, "*.log")}

	first := follow(t, agent, client.FollowOptions{Paths: paths})
	first.untilData(1, "one\n")
	first.untilData(2, "quiet\n")
	cursor := first.cursor
	first.close()

	// While nobody follows: more is written, the log is rotated to a name
	// that no pattern matches, and a new log is started.
	appendLocal(t, app, "two\n")
	if err := os.Rename(app, filepath.Join(dir, "app.1")); err != nil {
		t.Fatal(err)
	}
	writeLocal(t, app, "three\n")
	agent.Stop()
	restarted := mode.start(t)

	second := follow(t, restarted, client.FollowOptions{Paths: paths, Cursor: cursor})
	second.untilEvents("rotated 1 8")
	second.untilData(3, "three\n")
	if second.data[1] != "two\n" || second.data[2] != "" {
		t.Errorf("after the cursor: %q from the rotated log and %q from the quiet one, want only the line that was missing", second.data[1], second.data[2])
	}
	// The rotated log is found again, although its new name matches no
	// pattern, and delivered to its end from where the cursor stood. It is
	// still called what the client knows it as. The quiet log goes on from
	// its end.
	second.requireEvents("found 1 app.log 4", "found 2 other.log 6", "found 3 app.log 0", "rotated 1 8")

	// The cursor of the second request leads on from there.
	appendLocal(t, other, "more\n")
	second.close()
	third := follow(t, restarted, client.FollowOptions{Paths: paths, Cursor: second.cursor})
	third.untilData(1, "more\n")
	third.requireEvents("found 1 other.log 6", "found 2 app.log 6")
}

// Resume checks the last 256 delivered bytes. A change earlier in the
// file alone is indistinguishable from an append at that boundary.
func TestFollowResumesWhenOnlyTheFirstByteChanged(t *testing.T) {
	covers(t, "LOG-3", "ADR 0033")
	t.Parallel()
	agent := startAgent(t)
	path := filepath.Join(t.TempDir(), "app.log")
	tail := strings.Repeat("x", 256)
	writeLocal(t, path, "a"+tail)
	opts := client.FollowOptions{Paths: []string{path}, Once: true}
	first := follow(t, agent, opts)
	first.untilData(1, "a"+tail)
	first.close()

	writeLocal(t, path, "b"+tail+"more")
	opts.Cursor = first.cursor
	second := follow(t, agent, opts)
	if err := second.read(); err != nil {
		t.Fatal(err)
	}
	second.requireEvents("found 1 app.log 257")
	if got := second.data[1]; got != "more" {
		t.Errorf("resumed with %q, want only the appended bytes", got)
	}
}

// When a file that the cursor knew is gone, the agent says so and names
// the offset, instead of leaving a gap that nobody notices.
func TestFollowReportsAFileItLost(t *testing.T) {
	covers(t, "LOG-3", "LOG-4", "ADR 0033")
	t.Parallel()
	agent := startAgent(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "gone.log")
	writeLocal(t, path, "delivered\n")

	first := follow(t, agent, client.FollowOptions{Paths: []string{path}})
	first.untilData(1, "delivered\n")
	first.close()
	appendLocal(t, path, "never delivered\n")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	second := follow(t, agent, client.FollowOptions{Paths: []string{path}, Cursor: first.cursor})
	second.untilEvents("lost gone.log 10")
	// A file under the same name is a new one, from its start.
	writeLocal(t, path, "new\n")
	second.untilData(1, "new\n")
	second.requireEvents("lost gone.log 10", "found 1 gone.log 0")
}

func collectOnce(t *testing.T, agent *Agent, paths []string, cursor string) *followed {
	t.Helper()
	f := follow(t, agent, client.FollowOptions{Paths: paths, Cursor: cursor, Once: true})
	defer f.close()
	for {
		err := f.read()
		if errors.Is(err, io.EOF) {
			return f
		}
		if err != nil {
			t.Fatalf("a request with once ended with %v, want a normal end", err)
		}
	}
}

// With once, a request delivers what is there and ends normally. A client
// can collect logs at times of its own choosing that way, and still gets
// everything exactly once.
func TestFollowOnceEndsWhenEverythingIsDelivered(t *testing.T) {
	covers(t, "LOG-2", "LOG-3", "ADR 0033")
	t.Parallel()
	agent := startAgent(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "collected.log")
	paths := []string{filepath.Join(dir, "*.log")}

	nothing := collectOnce(t, agent, paths, "")
	if nothing.cursor == "" || len(nothing.events) != 0 {
		t.Fatalf("with no file there: cursor %q and events %q, want a cursor and no event", nothing.cursor, nothing.events)
	}
	writeLocal(t, path, "one\n")
	first := collectOnce(t, agent, paths, nothing.cursor)
	if first.data[1] != "one\n" {
		t.Errorf("the first collection delivered %q", first.data[1])
	}
	appendLocal(t, path, "two\n")
	second := collectOnce(t, agent, paths, first.cursor)
	if second.data[1] != "two\n" {
		t.Errorf("the second collection delivered %q, want only the new line", second.data[1])
	}
	second.requireEvents("found 1 collected.log 4")
	if again := collectOnce(t, agent, paths, second.cursor); again.data[1] != "" {
		t.Errorf("a collection with nothing new delivered %q", again.data[1])
	}
}

// What a follow request is refused for.
func TestFollowRequestsThatAreRefused(t *testing.T) {
	covers(t, "LOG-2", "ADR 0033")
	t.Parallel()
	agent := startAgent(t)
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "a.log")

	refused := map[string]client.FollowOptions{
		"no path":             {},
		"a relative path":     {Paths: []string{"logs/*.log"}},
		"a pattern left open": {Paths: []string{filepath.Join(filepath.Dir(path), "[a")}},
		"too many patterns":   {Paths: slicesOf(path, 65)},
	}
	for name, opts := range refused {
		_, err := agent.Client.Follow(ctx, opts)
		var response *client.Error
		if !errors.As(err, &response) || response.StatusCode != http.StatusBadRequest || response.Code != "invalid_request" {
			t.Errorf("%s: got %v, want 400 invalid_request", name, err)
		}
	}
	// Use a valid envelope for {"v":2,"f":[]}. A malformed envelope
	// would fail before the agent checks the version.
	const versionTwo = "q1YqU7Iy0lFKU7KKjq0FAA"
	for name, cursor := range map[string]string{"text": "not a cursor", "of another version": versionTwo} {
		_, err := agent.Client.Follow(ctx, client.FollowOptions{Paths: []string{path}, Cursor: cursor})
		var response *client.Error
		if !errors.As(err, &response) || response.StatusCode != http.StatusBadRequest || response.Code != "invalid_cursor" {
			t.Errorf("a cursor that is %s: got %v, want 400 invalid_cursor", name, err)
		}
	}
	at := "/v1/follow?path=" + url.QueryEscape(path)
	for name, request := range map[string]string{"once that is no flag": at + "&once=perhaps", "an unknown parameter": at + "&interval=1", "the cursor twice": at + "&cursor=a&cursor=b"} {
		if status, code := sendRaw(t, agent, http.MethodGet, request, ""); status != http.StatusBadRequest || code != "invalid_request" {
			t.Errorf("%s: status %d with code %q, want 400 invalid_request", name, status, code)
		}
	}
}

// slicesOf returns a list that holds value count times.
func slicesOf(value string, count int) []string {
	list := make([]string, count)
	for i := range list {
		list[i] = value
	}
	return list
}

// A checkpoint is usable only after normal completion without file errors.
func endCursor(t *testing.T, agent *Agent, paths []string, events ...string) string {
	t.Helper()
	f := follow(t, agent, client.FollowOptions{Paths: paths, Once: true, StartAtEnd: true})
	defer f.close()
	if err := f.read(); err != nil {
		t.Fatal(err)
	}
	if len(f.data) != 0 {
		t.Fatal("end checkpoint returned historical data")
	}
	f.requireEvents(events...)
	if err := f.read(); !errors.Is(err, io.EOF) {
		t.Fatalf("expected normal completion after the checkpoint, got %v", err)
	}
	return f.cursor
}

func TestFollowFromEnd(t *testing.T) {
	covers(t, "LOG-2", "LOG-3", "LOG-4", "ADR 0033")
	t.Parallel()
	bothModes(t, followFromEnd)
}

func followFromEnd(t *testing.T, mode agentMode) {
	agent := mode.start(t)
	dir := t.TempDir()
	paths := []string{filepath.Join(dir, "*.log")}
	empty := endCursor(t, agent, paths)
	app := filepath.Join(dir, "app.log")
	writeLocal(t, app, "ready\n")
	late := follow(t, agent, client.FollowOptions{Paths: paths, Cursor: empty, Once: true})
	late.untilData(1, "ready\n")
	late.requireEvents("found 1 app.log 0")
	late.close()

	other := filepath.Join(dir, "other.log")
	writeLocal(t, other, "previous")
	cursor := endCursor(t, agent, paths, "found 1 app.log 6", "found 2 other.log 8")
	// Delayed output from an earlier case can arrive past the checkpoint.
	// Attribution still belongs to the framework.
	const appended = "case 1 finished\ncase 2 ready\n"
	appendLocal(t, app, appended)
	if err := os.Rename(app, filepath.Join(dir, "app.1")); err != nil {
		t.Fatal(err)
	}
	writeLocal(t, app, "new\n")
	writeLocal(t, other, "short")
	agent.Stop()
	resumed := follow(t, mode.start(t), client.FollowOptions{Paths: paths, Cursor: cursor, Once: true})
	resumed.untilData(1, appended)
	resumed.untilData(2, "short")
	resumed.untilData(3, "new\n")
	resumed.requireEvents("found 1 app.log 6", "found 2 other.log 8", "truncated 2", "found 3 app.log 0", "rotated 1 35")
}

func TestEndCursorRequiresOnceAndNoCursor(t *testing.T) {
	covers(t, "LOG-2", "LOG-3", "ADR 0033")
	t.Parallel()
	agent := startAgent(t)
	path := filepath.Join(t.TempDir(), "app.log")
	opts := client.FollowOptions{Paths: []string{path}, StartAtEnd: true}
	_, err := agent.Client.Follow(caseContext(t), opts)
	requireErrorCode(t, err, http.StatusBadRequest, "invalid_request")
	opts.Once = true
	opts.Cursor = endCursor(t, agent, opts.Paths)
	_, err = agent.Client.Follow(caseContext(t), opts)
	requireErrorCode(t, err, http.StatusBadRequest, "invalid_request")
	at := "/v1/follow?path=" + url.QueryEscape(path) + "&once=true&start="
	for _, value := range []string{"", "beginning", "end&start=end", "end&cursor=", "end&cursor=invalid", "end&heartbeat_seconds=1"} {
		if status, code := sendRaw(t, agent, http.MethodGet, at+value, ""); status != http.StatusBadRequest || code != "invalid_request" {
			t.Errorf("start=%s: got %d %q, want 400 invalid_request", value, status, code)
		}
	}
}

// An incomplete checkpoint must be distinguishable from an empty match.
func TestEndCursorReportsUnreadableFile(t *testing.T) {
	covers(t, "LOG-2", "LOG-3", "ADR 0033")
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires Unix permission bits and an ordinary account")
	}
	t.Parallel()
	agent := startAgent(t)
	dir := t.TempDir()
	bad, good := filepath.Join(dir, "bad.log"), filepath.Join(dir, "good.log")
	writeLocal(t, good, "old")
	writeLocal(t, bad, "hidden")
	if err := os.Chmod(bad, 0); err != nil {
		t.Fatal(err)
	}
	opts := client.FollowOptions{Paths: []string{bad, good}, Once: true, StartAtEnd: true}
	f := follow(t, agent, opts)
	batch, err := f.stream.Next()
	if err != nil {
		t.Fatal(err)
	}
	if batch.Cursor == "" || len(batch.Events) != 2 || batch.Events[0].Event != client.FollowError ||
		batch.Events[0].Path != bad || batch.Events[0].Message == "" || batch.Events[1].Event != client.FollowFound {
		t.Fatalf("want a file error and a checkpoint for the readable file, got %+v", batch)
	}
	if err := f.read(); !errors.Is(err, io.EOF) {
		t.Fatalf("end of checkpoint: %v", err)
	}
	if err := os.Chmod(bad, 0600); err != nil {
		t.Fatal(err)
	}
	// Inspect this partial cursor only to verify that the failed file has
	// no position. A controller should reject it before triggering work.
	opts.Cursor, opts.StartAtEnd = batch.Cursor, false
	resumed := follow(t, agent, opts)
	resumed.untilData(2, "hidden")
	resumed.requireEvents("found 1 good.log 3", "found 2 bad.log 0")
}
