package process

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/bhilton/remote-agent/internal/state"
)

// Store is the directory that holds one directory per process.
type Store struct {
	root string
}

// NewStore returns the store at root, which is created when the first
// process is.
func NewStore(root string) *Store {
	return &Store{root: root}
}

// Dir returns the directory of the process with the given ID. The caller
// must have checked the ID with ValidID.
func (s *Store) Dir(id string) Dir {
	return Dir(filepath.Join(s.root, id))
}

// Create writes the records of a newly accepted process and returns its
// directory. request must have been normalized.
//
// request.json is written last and under a temporary name first. A
// directory without it was never completed and is not a process, so a crash
// in the middle leaves nothing that could be mistaken for one.
func (s *Store) Create(id string, request *Request, acceptedAt time.Time) (Dir, error) {
	dir := s.Dir(id)
	if err := os.MkdirAll(string(dir), state.DirMode); err != nil {
		return "", err
	}
	record := RequestRecord{
		Format:      formatVersion,
		ID:          id,
		RequestID:   request.RequestID,
		Fingerprint: request.Fingerprint(),
		AcceptedAt:  acceptedAt,
		Argv:        request.Argv,
		Cwd:         request.Cwd,
		Env:         request.Env,
		Capture:     request.Capture,
		Labels:      request.Labels,
	}
	if request.Script != "" {
		name, content := ScriptFileFor(request.Script)
		if err := state.WriteFileDurable(dir.ScriptFile(name), content); err != nil {
			return "", fmt.Errorf("script file: %w", err)
		}
		record.ScriptFile = name
	}
	if err := writeRecord(dir.requestFile(), record); err != nil {
		return "", err
	}
	return dir, nil
}

// Load returns the process with the given ID, or ErrNotFound.
func (s *Store) Load(id string) (*Process, error) {
	if !ValidID(id) {
		return nil, ErrNotFound
	}
	return s.Dir(id).Load()
}

// All returns every process, oldest first. A process whose records cannot be
// read is passed to unreadable and left out, so that one damaged directory
// does not hide the others.
func (s *Store) All(unreadable func(id string, err error)) ([]*Process, error) {
	// ReadDir returns the names sorted, and IDs sort by the time they were
	// made.
	entries, err := os.ReadDir(s.root)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	processes := []*Process{}
	for _, entry := range entries {
		if !entry.IsDir() || !ValidID(entry.Name()) {
			continue
		}
		process, err := s.Dir(entry.Name()).Load()
		switch {
		case errors.Is(err, ErrNotFound):
			// A directory that was never completed.
		case err != nil:
			unreadable(entry.Name(), err)
		default:
			processes = append(processes, process)
		}
	}
	return processes, nil
}
