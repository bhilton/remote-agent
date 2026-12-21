package process

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var (
	acceptedAt = time.Date(2026, 12, 7, 10, 15, 0, 0, time.UTC)
	startedAt  = acceptedAt.Add(20 * time.Millisecond)
	finishedAt = acceptedAt.Add(3 * time.Second)
)

const testID = "01ARYZ6S410000000000000000"

// created records a request in a new store and returns its directory.
func created(t *testing.T, request Request) (*Store, Dir) {
	t.Helper()
	if err := request.Normalize(); err != nil {
		t.Fatal(err)
	}
	store := NewStore(filepath.Join(t.TempDir(), "processes"))
	dir, err := store.Create(testID, &request, acceptedAt, "")
	if err != nil {
		t.Fatal(err)
	}
	return store, dir
}

func appendEvents(t *testing.T, dir Dir, events ...Event) {
	t.Helper()
	journal, err := OpenJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	for _, event := range events {
		if err := journal.Append(event); err != nil {
			t.Fatal(err)
		}
	}
}

func appendRaw(t *testing.T, dir Dir, text string) {
	t.Helper()
	file, err := os.OpenFile(dir.runnerFile(), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

func load(t *testing.T, dir Dir) *Process {
	t.Helper()
	p, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// A process is whatever its records say, at every point of its life.
func TestLoadFollowsTheRecords(t *testing.T) {
	_, dir := created(t, Request{RequestID: "r1", Argv: []string{"prog", "a"}, Labels: map[string]string{"task": "7"}})

	p := load(t, dir)
	if p.State != StateAccepted || p.ID != testID || p.RequestID != "r1" || !p.AcceptedAt.Equal(acceptedAt) {
		t.Errorf("after the request: %+v", p)
	}
	if p.PID != 0 || !p.StartedAt.IsZero() || p.Finished() {
		t.Errorf("an accepted process has a start or an end: %+v", p)
	}
	if finished, err := dir.Finished(); err != nil || finished {
		t.Errorf("Finished() = %v, %v for an accepted process", finished, err)
	}

	appendEvents(t, dir, Started(startedAt, 4312, 4300))
	p = load(t, dir)
	if p.State != StateRunning || p.PID != 4312 || !p.StartedAt.Equal(startedAt) || p.Finished() {
		t.Errorf("after the start: %+v", p)
	}

	appendEvents(t, dir, Exited(finishedAt, 3))
	p = load(t, dir)
	if p.State != StateFinished || p.Outcome != OutcomeExited || p.ExitCode == nil || *p.ExitCode != 3 || !p.FinishedAt.Equal(finishedAt) {
		t.Errorf("after the end: %+v", p)
	}
	if p.PID != 4312 || !p.StartedAt.Equal(startedAt) || p.Labels["task"] != "7" {
		t.Errorf("the end lost what was known before: %+v", p)
	}
	if finished, err := dir.Finished(); err != nil || !finished {
		t.Errorf("Finished() = %v, %v for a finished process", finished, err)
	}
}

func TestLoadReportsAFailedStart(t *testing.T) {
	_, dir := created(t, Request{Argv: []string{"prog"}})
	appendEvents(t, dir, StartFailed(finishedAt, "no such program"))
	p := load(t, dir)
	if p.State != StateFinished || p.Outcome != OutcomeStartFailed || p.Detail != "no such program" || p.ExitCode != nil {
		t.Errorf("got %+v", p)
	}
}

// The runner can be cut off in the middle of a line, by a crash of the
// machine or simply because a reader looks while it writes. The complete
// lines before it still count, and the cut line counts for nothing.
func TestLoadIgnoresALineThatIsNotComplete(t *testing.T) {
	_, dir := created(t, Request{Argv: []string{"prog"}})
	appendEvents(t, dir, Started(startedAt, 4312, 4300))
	appendRaw(t, dir, `{"format":2,"event":"finished","time":"2026-12-07T10:15:03Z","outco`)

	p := load(t, dir)
	if p.State != StateRunning || p.PID != 4312 {
		t.Errorf("got %+v, want the running process of the complete line", p)
	}
	if finished, err := dir.Finished(); err != nil || finished {
		t.Errorf("Finished() = %v, %v, want false for a cut line", finished, err)
	}
}

// A newer runner may record events and fields this version does not know.
// The agent that serves its records must still read the rest.
func TestLoadIgnoresEventsAndFieldsItDoesNotKnow(t *testing.T) {
	_, dir := created(t, Request{Argv: []string{"prog"}})
	appendRaw(t, dir, `{"format":2,"event":"started","time":"2026-12-07T10:15:00.02Z","pid":4312,"runner_pid":4300,"added_later":true}`+"\n")
	appendRaw(t, dir, `{"format":2,"event":"stop_received","time":"2026-12-07T10:15:01Z"}`+"\n")

	p := load(t, dir)
	if p.State != StateRunning || p.PID != 4312 {
		t.Errorf("got %+v, want the running process", p)
	}
}

// A record in a format this version cannot read is refused, not guessed at.
func TestLoadRefusesAnotherRecordFormat(t *testing.T) {
	_, dir := created(t, Request{Argv: []string{"prog"}})
	appendRaw(t, dir, `{"format":3,"event":"started","time":"2026-12-07T10:15:00.02Z"}`+"\n")
	if _, err := dir.Load(); err == nil || !strings.Contains(err.Error(), "format 3") {
		t.Errorf("error = %v, want one that names the format", err)
	}
}

// The agent's verdict gives an outcome to a process whose runner recorded
// none. When the runner did record one, it saw the command end, and wins.
func TestVerdict(t *testing.T) {
	t.Run("stands in for a missing outcome", func(t *testing.T) {
		_, dir := created(t, Request{Argv: []string{"prog"}})
		appendEvents(t, dir, Started(startedAt, 4312, 4300))
		if err := dir.WriteVerdict(Verdict{Time: finishedAt, Outcome: OutcomeInterrupted, Detail: "the runner was lost"}); err != nil {
			t.Fatal(err)
		}
		p := load(t, dir)
		if p.Outcome != OutcomeInterrupted || p.Detail != "the runner was lost" || p.ExitCode != nil || !p.FinishedAt.Equal(finishedAt) {
			t.Errorf("got %+v", p)
		}
		if p.PID != 4312 {
			t.Errorf("the verdict lost the process ID: %+v", p)
		}
		if finished, err := dir.Finished(); err != nil || !finished {
			t.Errorf("Finished() = %v, %v", finished, err)
		}
	})
	t.Run("gives way to the runner's outcome", func(t *testing.T) {
		_, dir := created(t, Request{Argv: []string{"prog"}})
		appendEvents(t, dir, Started(startedAt, 4312, 4300), Exited(finishedAt, 0))
		if err := dir.WriteVerdict(Verdict{Time: finishedAt.Add(time.Second), Outcome: OutcomeInterrupted, Detail: "late"}); err != nil {
			t.Fatal(err)
		}
		p := load(t, dir)
		if p.Outcome != OutcomeExited || p.ExitCode == nil || *p.ExitCode != 0 || p.Detail != "" {
			t.Errorf("got %+v, want the runner's outcome", p)
		}
	})
}

func TestCapturedStreams(t *testing.T) {
	cases := map[string]struct {
		capture        Capture
		stdout, stderr bool
	}{
		"both in files":    {Capture{}, true, true},
		"both in one file": {Capture{Stdout: CaptureFile, Stderr: CaptureStdout}, true, false},
		"only stderr":      {Capture{Stdout: CaptureDiscard, Stderr: CaptureFile}, false, true},
		"nothing":          {Capture{Stdout: CaptureDiscard, Stderr: CaptureDiscard}, false, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, dir := created(t, Request{Argv: []string{"prog"}, Capture: tc.capture})
			p := load(t, dir)
			if (p.Stdout != nil) != tc.stdout || (p.Stderr != nil) != tc.stderr {
				t.Errorf("stdout reported: %v, stderr reported: %v; want %v and %v", p.Stdout != nil, p.Stderr != nil, tc.stdout, tc.stderr)
			}
		})
	}
}

func TestOutputSizeIsTheSizeOfTheFile(t *testing.T) {
	_, dir := created(t, Request{Argv: []string{"prog"}})
	if p := load(t, dir); p.Stdout.Size != 0 {
		t.Errorf("size = %d before the file exists, want 0", p.Stdout.Size)
	}
	if err := os.WriteFile(dir.StdoutFile(), []byte("12345"), 0o600); err != nil {
		t.Fatal(err)
	}
	if p := load(t, dir); p.Stdout.Size != 5 || p.Stdout.Path != dir.StdoutFile() {
		t.Errorf("got %+v, want 5 bytes at %s", p.Stdout, dir.StdoutFile())
	}
}

// The script is kept as a file next to the request, and the request names
// it relative to the process directory: the state location can be mounted
// at another path the next time it is read (ADR 0010).
func TestCreateWritesTheScriptFile(t *testing.T) {
	_, dir := created(t, Request{Script: "echo one"})
	record, err := dir.ReadRequest()
	if err != nil {
		t.Fatal(err)
	}
	if record.ScriptFile == "" || filepath.IsAbs(record.ScriptFile) || len(record.Argv) != 0 {
		t.Fatalf("the request names the script file as %q with argv %q", record.ScriptFile, record.Argv)
	}
	content, err := os.ReadFile(dir.ScriptFile(record.ScriptFile))
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "echo one" {
		t.Errorf("the script file holds %q", content)
	}
	if p := load(t, dir); p.ScriptFile != dir.ScriptFile(record.ScriptFile) {
		t.Errorf("ScriptFile = %q, want the path in the process directory", p.ScriptFile)
	}
}

func TestStoreLoad(t *testing.T) {
	store, _ := created(t, Request{Argv: []string{"prog"}})
	if p, err := store.Load(testID); err != nil || p.ID != testID {
		t.Errorf("Load = %+v, %v", p, err)
	}
	for _, id := range []string{"01ARYZ6S410000000000000001", "..", "", "not-an-id"} {
		if _, err := store.Load(id); !errors.Is(err, ErrNotFound) {
			t.Errorf("Load(%q) error = %v, want ErrNotFound", id, err)
		}
	}
}

// One damaged or missing request must not hide the other processes.
func TestStoreAll(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "processes"))
	if all, err := store.All(nil); err != nil || len(all) != 0 {
		t.Fatalf("All() of a store that does not exist yet = %v, %v", all, err)
	}

	ids := []string{"01ARYZ6S410000000000000003", "01ARYZ6S410000000000000001", "01ARYZ6S410000000000000002"}
	for _, id := range ids {
		request := Request{Argv: []string{"prog"}}
		if err := request.Normalize(); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Create(id, &request, acceptedAt, ""); err != nil {
			t.Fatal(err)
		}
	}
	// A missing request, a malformed request, and
	// things that are not process directories at all.
	const missing, damaged = "01ARYZ6S410000000000000004", "01ARYZ6S410000000000000005"
	for _, id := range []string{missing, damaged, "notes"} {
		if err := os.MkdirAll(string(store.Dir(id)), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(store.Dir(damaged).requestFile(), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store.root, "01ARYZ6S410000000000000006"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	var unreadable []string
	all, err := store.All(func(id string, err error) { unreadable = append(unreadable, id) })
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range all {
		got = append(got, p.ID)
	}
	want := "01ARYZ6S410000000000000001 01ARYZ6S410000000000000002 01ARYZ6S410000000000000003"
	if strings.Join(got, " ") != want {
		t.Errorf("All() = %v, want %s", got, want)
	}
	if len(unreadable) != 2 || unreadable[0] != missing || unreadable[1] != damaged {
		t.Errorf("reported as unreadable: %v, want %s and %s", unreadable, missing, damaged)
	}
}
