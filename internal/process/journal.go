package process

import (
	"encoding/json"
	"io"
	"os"

	"github.com/bhilton/remote-agent/internal/state"
)

type journalFile interface {
	io.WriteCloser
	Sync() error
}

// Journal is runner.ndjson, open for the runner to add events to.
type Journal struct {
	file    journalFile
	partial bool
}

// OpenJournal opens the journal of the process in dir, creating it when it
// does not exist. An existing journal must be empty or end in a newline.
// Only the original handle knows about a partial write.
func OpenJournal(dir Dir) (*Journal, error) {
	file, err := os.OpenFile(dir.runnerFile(), os.O_WRONLY|os.O_CREATE|os.O_APPEND, state.FileMode)
	if err != nil {
		return nil, err
	}
	return &Journal{file: file}, nil
}

// Append flushes each event synchronously to reduce the risk of losing
// evidence on reboot, even when slow storage delays notification (ADR 0004).
func (j *Journal) Append(event Event) error {
	line, err := json.Marshal(event)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	if j.partial {
		// A newline alone could turn an unterminated object into valid
		// cgroup recovery evidence. Mark it invalid first (ADR 0004).
		line = append([]byte("!\n"), line...)
	}
	n, err := j.file.Write(line)
	// A short write can stop anywhere, even just after the separator.
	if n > 0 {
		j.partial = line[n-1] != '\n'
	}
	if err != nil {
		return err
	}
	return j.file.Sync()
}

// Close closes the journal.
func (j *Journal) Close() error {
	return j.file.Close()
}
