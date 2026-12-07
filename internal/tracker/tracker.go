// Package tracker is the agent's side of tracked processes. It records a
// request, starts the runner that owns the process (ADR 0009), and answers
// questions about processes from their records on disk.
//
// The tracker holds no process state of its own. What it keeps in memory can
// be rebuilt from the records at any time: which request IDs were used, and
// which runners this agent started and is therefore told about when they
// end.
package tracker

import (
	"errors"
	"log/slog"
	"os/exec"
	"sync"

	"github.com/bhilton/remote-agent/internal/process"
)

// ErrRequestIDReused means a start request carried the request ID of an
// earlier request with different content.
var ErrRequestIDReused = errors.New("the request ID was already used for a different request")

// Options are what a Tracker is built from.
type Options struct {
	// Store holds the records.
	Store *process.Store
	// Log is the agent's log.
	Log *slog.Logger
	// RunnerCommand returns the command that runs the runner role for the
	// process in dir. It is called once for each attempt to start a runner.
	RunnerCommand func(dir process.Dir) *exec.Cmd
}

// Tracker starts processes and reports on them. It is safe for use by
// several goroutines.
type Tracker struct {
	store         *process.Store
	log           *slog.Logger
	runnerCommand func(process.Dir) *exec.Cmd
	changes       *changes
	warnAboutJob  sync.Once

	// mu makes starting a process one step: looking up the request ID,
	// making the next ID and recording the request.
	mu          sync.Mutex
	ids         process.IDs
	byRequestID map[string]string
}

// New returns a tracker for the processes in the store. It reads the records
// that are already there, so that a request repeated after an agent restart
// is still recognized.
func New(opts Options) (*Tracker, error) {
	t := &Tracker{
		store:         opts.Store,
		log:           opts.Log,
		runnerCommand: opts.RunnerCommand,
		changes:       newChanges(),
		byRequestID:   map[string]string{},
	}
	known, err := t.store.All(t.reportUnreadable)
	if err != nil {
		return nil, err
	}
	for _, p := range known {
		if p.RequestID != "" {
			t.byRequestID[p.RequestID] = p.ID
		}
	}
	return t, nil
}

func (t *Tracker) reportUnreadable(id string, err error) {
	t.log.Warn("the records of a process cannot be read", "process_id", id, "error", err.Error())
}

// Get returns the process with the given ID, or process.ErrNotFound.
func (t *Tracker) Get(id string) (*process.Process, error) {
	return t.store.Load(id)
}

// Filter selects processes in a list. The zero Filter selects all of them.
type Filter struct {
	// State, when not empty, selects processes in that state.
	State string
	// Labels selects processes that carry every one of these labels with
	// the given value.
	Labels map[string]string
}

func (f Filter) matches(p *process.Process) bool {
	if f.State != "" && p.State != f.State {
		return false
	}
	for name, value := range f.Labels {
		if got, ok := p.Labels[name]; !ok || got != value {
			return false
		}
	}
	return true
}

// List returns the processes that the filter selects, oldest first.
func (t *Tracker) List(filter Filter) ([]*process.Process, error) {
	all, err := t.store.All(t.reportUnreadable)
	if err != nil {
		return nil, err
	}
	selected := []*process.Process{}
	for _, p := range all {
		if filter.matches(p) {
			selected = append(selected, p)
		}
	}
	return selected, nil
}
