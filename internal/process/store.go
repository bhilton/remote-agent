package process

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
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
// directory. request must have been normalized. bootID is the boot identity
// of the system now (ADR 0023).
//
// request.json is written last and under a temporary name first. A
// directory without it was never completed and is not a process, so a crash
// in the middle leaves nothing that could be mistaken for one.
func (s *Store) Create(id string, request *Request, acceptedAt time.Time, bootID string) (Dir, error) {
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
		BootID:      bootID,
		// The record holds every value spelled out, so that what a process
		// was started with does not depend on the defaults of whichever
		// version reads the record later.
		TimeoutSeconds:   request.TimeoutSeconds,
		GraceSeconds:     graceOf(request),
		LeftoverChildren: LeftoverStop,
	}
	if request.LeftoverChildren == LeftoverKeep {
		record.LeftoverChildren = LeftoverKeep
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

func graceOf(request *Request) *int64 {
	grace := int64(DefaultGraceSeconds)
	if request.GraceSeconds != nil {
		grace = *request.GraceSeconds
	}
	return &grace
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

// removingMark is in the name of a process directory that is being removed.
// Such a name is not a process ID, so the directory is no process to any
// reader.
const removingMark = ".removing"

// Remove removes the records and the captured output of a process.
//
// The directory is first given a name that is no process ID, in one step,
// and removed after that. A reader therefore sees the whole process or none
// of it, and a removal that is cut short leaves nothing that looks like a
// process; RemoveLeftovers finishes it later.
//
// On Windows the rename fails while any program has a file in the directory
// open. The process is then still there, unchanged, and the error says so.
func (s *Store) Remove(id string) error {
	if !ValidID(id) {
		return ErrNotFound
	}
	doomed := filepath.Join(s.root, id+removingMark)
	if err := state.RenameReplacing(string(s.Dir(id)), doomed); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return ErrNotFound
		}
		return fmt.Errorf("removing process %s: %w", id, err)
	}
	if err := os.RemoveAll(doomed); err != nil {
		return fmt.Errorf("removing process %s: %w", id, err)
	}
	return nil
}

// RemoveLeftovers removes what earlier removals did not finish. A directory
// that still cannot be removed is passed to failed.
func (s *Store) RemoveLeftovers(failed func(name string, err error)) {
	entries, _ := os.ReadDir(s.root)
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasSuffix(entry.Name(), removingMark) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(s.root, entry.Name())); err != nil {
			failed(entry.Name(), err)
		}
	}
}
