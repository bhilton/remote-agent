package process

import (
	"encoding/json"
	"os"
	"time"

	"github.com/bhilton/remote-agent/internal/state"
)

// Journal is runner.ndjson, open for the runner to add events to.
type Journal struct {
	file               *os.File
	Begin, Write, Sync time.Time
}

// OpenJournal opens the journal of the process in dir, creating it when it
// does not exist.
func OpenJournal(dir Dir) (*Journal, error) {
	file, err := os.OpenFile(dir.runnerFile(), os.O_WRONLY|os.O_CREATE|os.O_APPEND, state.FileMode)
	if err != nil {
		return nil, err
	}
	return &Journal{file: file}, nil
}

// Append adds one event and flushes it to disk, so that the event survives a
// crash of the machine right after. A process has two or three events, so
// the flushes cost little (ADR 0004 leaves only captured output unflushed).
func (j *Journal) Append(event Event) error {
	j.Begin = time.Now()
	line, err := json.Marshal(event)
	if err != nil {
		return err
	}
	// The line goes out in one write, so a reader sees all of it or none.
	if _, err := j.file.Write(append(line, '\n')); err != nil {
		return err
	}
	j.Write = time.Now()
	err = j.file.Sync()
	j.Sync = time.Now()
	return err
}

// Close closes the journal.
func (j *Journal) Close() error {
	return j.file.Close()
}
