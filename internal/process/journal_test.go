package process

import (
	"bytes"
	"encoding/json"
	"io"
	"testing"
)

// shortJournal fails one write after the selected byte count, including
// the case where the whole line reached the file despite the error.
type shortJournal struct {
	journalFile
	cut int
}

func (s *shortJournal) Write(data []byte) (int, error) {
	if s.cut < 0 {
		return s.journalFile.Write(data)
	}
	cut := s.cut
	s.cut = -1
	n, err := s.journalFile.Write(data[:cut])
	if err != nil {
		return n, err
	}
	return n, io.ErrShortWrite
}

func journalLine(t *testing.T, event Event) string {
	t.Helper()
	data, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	return string(data) + "\n"
}

func journalStart() Event {
	return Started(startedAt, 4312, 4300)
}

func TestStopWithoutVisibleEscalationAfterWriteFailure(t *testing.T) {
	_, dir := created(t, Request{Argv: []string{"prog"}})
	appendEvents(t, dir, journalStart(), Stopping(stopAt, StopClient))
	j := openShortJournal(t, dir, 0)
	if err := j.Append(Killed(killAt)); err != io.ErrShortWrite {
		t.Fatalf("writing escalation returned %v, want short write", err)
	}
	if err := j.Append(Stopped(finishedAt, StopClient, nil)); err != nil {
		t.Fatal(err)
	}
	p := load(t, dir)
	want := Stop{Reason: StopClient, RequestedAt: stopAt, Forced: false}
	if p.Outcome != OutcomeStopped || p.Stop == nil || *p.Stop != want {
		t.Fatalf("got %q and stop %+v, want stopped with %+v", p.Outcome, p.Stop, want)
	}
}

func openShortJournal(t *testing.T, dir Dir, cut int) *Journal {
	t.Helper()
	j, err := OpenJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { j.Close() })
	j.file = &shortJournal{journalFile: j.file, cut: cut}
	return j
}

func startWithShortWrite(t *testing.T, dir Dir, cut int) *Journal {
	t.Helper()
	j := openShortJournal(t, dir, cut)
	if err := j.Append(journalStart()); err != io.ErrShortWrite {
		t.Fatalf("start: %v", err)
	}
	return j
}

func TestExitAfterPartialJournalWrite(t *testing.T) {
	_, dir := created(t, Request{Argv: []string{"prog"}})
	j := startWithShortWrite(t, dir, 14)
	if err := j.Append(Exited(finishedAt, 6)); err != nil {
		t.Fatal(err)
	}
	p := load(t, dir)
	if p.Outcome != OutcomeExited || p.ExitCode == nil || *p.ExitCode != 6 {
		t.Fatalf("got %q, want exited with code 6", p.Outcome)
	}
}

func TestJournalUnterminatedStart(t *testing.T) {
	_, dir := created(t, Request{Argv: []string{"prog"}})
	line := journalLine(t, journalStart())
	j := startWithShortWrite(t, dir, len(line)-1)
	// Load accepts a complete JSON object at EOF until the next append
	// makes the damage explicit.
	if p := load(t, dir); p.PID != 4312 || !p.StartedAt.Equal(startedAt) {
		t.Fatalf("before exit: %+v", p)
	}
	if err := j.Append(Exited(finishedAt, 6)); err != nil {
		t.Fatal(err)
	}
	if p := load(t, dir); p.PID != 0 || !p.StartedAt.IsZero() || p.Outcome != OutcomeExited {
		t.Fatalf("after exit: %+v", p)
	}
}

type memoryJournal struct {
	data          bytes.Buffer
	writes, syncs int
	syncErr       error
}

func (m *memoryJournal) Write(data []byte) (int, error) {
	m.writes++
	return m.data.Write(data)
}

func (m *memoryJournal) Sync() error {
	m.syncs++
	return m.syncErr
}

func (m *memoryJournal) Close() error { return nil }

func TestJournalSyncError(t *testing.T) {
	start, exit := Started(startedAt, 1, 2), Exited(finishedAt, 6)
	m := &memoryJournal{syncErr: io.ErrClosedPipe}
	j := Journal{file: m}
	if err := j.Append(start); err != io.ErrClosedPipe {
		t.Fatalf("start: %v", err)
	}
	m.syncErr = nil
	if err := j.Append(exit); err != nil {
		t.Fatal(err)
	}
	want := journalLine(t, start) + journalLine(t, exit)
	if m.writes != 2 || m.syncs != 2 || m.data.String() != want {
		t.Fatalf("%d writes, %d syncs, data %q", m.writes, m.syncs, m.data.String())
	}
}

func TestJournalWriteBoundaries(t *testing.T) {
	for _, event := range []Event{Started(startedAt, 1, 2), Stopping(startedAt, StopClient), Killed(startedAt)} {
		testJournalCuts(t, event, false)
	}
	// Fail again anywhere in the write that isolates an earlier fragment.
	t.Run("after_partial_write", func(t *testing.T) {
		testJournalCuts(t, Stopping(startedAt, StopClient), true)
	})
}

func testJournalCuts(t *testing.T, event Event, partial bool) {
	t.Helper()
	exit := Exited(finishedAt, 6)
	last := journalLine(t, exit)
	line := journalLine(t, event)
	if partial {
		line = "!\n" + line
	}
	for cut := 0; cut <= len(line); cut++ {
		var m memoryJournal
		file := &shortJournal{journalFile: &m}
		j := Journal{file: file}
		want := ""
		writes := 2
		if partial {
			file.cut = 1
			if err := j.Append(Started(startedAt, 1, 2)); err != io.ErrShortWrite {
				t.Fatalf("first: %v", err)
			}
			want = "{"
			writes++
		}
		file.cut = cut
		if err := j.Append(event); err != io.ErrShortWrite {
			t.Fatalf("%s cut %d: %v", event.Event, cut, err)
		}
		if err := j.Append(exit); err != nil {
			t.Fatal(err)
		}
		want += line[:cut]
		if want != "" && want[len(want)-1] != '\n' {
			want += "!\n"
		}
		want += last
		if m.data.String() != want || m.writes != writes || m.syncs != 1 {
			t.Fatalf("%s cut %d: %d writes, %d syncs, got %q, want %q", event.Event, cut, m.writes, m.syncs, m.data.String(), want)
		}
	}
}
