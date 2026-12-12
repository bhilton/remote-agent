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

// IDs returns the IDs of the process directories, oldest first. Every
// directory whose name has the form of an ID is one, whether or not its
// records can be read; a directory that was never completed is among them.
// Only the names are read, which is far cheaper than the records.
func (s *Store) IDs() ([]string, error) {
	// ReadDir returns the names sorted, and IDs sort by the time they were
	// made.
	entries, err := os.ReadDir(s.root)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	// Nearly every entry is a process directory, so one allocation of that
	// size holds them all; this runs for every list request.
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() && ValidID(entry.Name()) {
			ids = append(ids, entry.Name())
		}
	}
	return ids, nil
}

// All returns every process, oldest first. A process whose records cannot be
// read is passed to unreadable and left out, so that one damaged directory
// does not hide the others.
func (s *Store) All(unreadable func(id string, err error)) ([]*Process, error) {
	ids, err := s.IDs()
	if err != nil {
		return nil, err
	}
	processes := []*Process{}
	for _, id := range ids {
		process, err := s.Dir(id).Load()
		switch {
		case errors.Is(err, ErrNotFound):
			// A directory that was never completed.
		case err != nil:
			unreadable(id, err)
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

// Withdrawn is the directory of a process that was taken out of the store.
// It is no process to any reader, and only uses disk space.
type Withdrawn string

// Withdraw takes a process out of the store in one step and returns what is
// left to remove.
//
// The directory is given a name that is no process ID. A reader therefore
// sees the whole process or none of it, and a removal that is cut short
// after this step leaves nothing that looks like a process; RemoveLeftovers
// finishes it later.
//
// This is the step that removes the process. It is separate from removing
// the directory because that can take long and can fail part way, and a
// caller that keeps something in step with the store must do so here, where
// the process goes, and not after the directory has gone.
//
// On Windows the rename fails while any program has a file in the directory
// open. The process is then still there, unchanged, and the error says so.
func (s *Store) Withdraw(id string) (Withdrawn, error) {
	if !ValidID(id) {
		return "", ErrNotFound
	}
	doomed := filepath.Join(s.root, id+removingMark)
	if err := state.RenameReplacing(string(s.Dir(id)), doomed); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", ErrNotFound
		}
		return "", fmt.Errorf("removing process %s: %w", id, err)
	}
	return Withdrawn(doomed), nil
}

// Remove removes the directory with everything in it. What a failure leaves
// behind is removed by RemoveLeftovers.
func (w Withdrawn) Remove() error {
	return os.RemoveAll(string(w))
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
