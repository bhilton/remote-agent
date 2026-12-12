// Package tracker is the agent's side of tracked processes. It records a
// request, starts the runner that owns the process (ADR 0009), and answers
// questions about processes from their records on disk.
//
// The tracker holds no process state of its own. What it keeps in memory can
// be rebuilt from the records at any time: which request IDs were used, and
// which runners this agent started and is therefore told about when they
// end.
//
// The one thing a restart can lose is where the ID generator stands. A new
// tracker starts it after the newest process directory, so it is behind the
// old one when the newest processes were removed in between (ADR 0039).
//
// A process is only ever reported as not finished while its runner is alive.
// The tracker waits for the runners it started itself. For every other
// process it looks at the runner lock (ADR 0029) whenever it reads the
// records, and gives the process an outcome when the runner is gone. That
// covers a runner that was lost while no agent ran, a restart of the system,
// and a runner of an earlier agent that is lost later.
package tracker

import (
	"errors"
	"log/slog"
	"os/exec"
	"sync"
	"time"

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
	// BootID is the boot identity of the system now (ADR 0023). It may be
	// empty when it could not be read; a restart of the system is then
	// reported like a lost runner.
	BootID string
	// MaxAge is how long the records of a finished process are kept before
	// RemoveExpired removes them. Zero keeps them for ever.
	MaxAge time.Duration
}

// Tracker starts processes and reports on them. It is safe for use by
// several goroutines.
type Tracker struct {
	store         *process.Store
	log           *slog.Logger
	runnerCommand func(process.Dir) *exec.Cmd
	bootID        string
	maxAge        time.Duration
	changes       *changes
	warnAboutJob  sync.Once
	warnAboutLock sync.Once

	// stopMu makes asking for a stop one step: looking whether a request
	// is there and writing one.
	stopMu sync.Mutex

	// mu makes starting a process one step: looking up the request ID,
	// making the next ID and recording the request. Taking a process out
	// of the store and freeing its request ID is one step under it too.
	// byRequestID must name a process that is in the store whenever mu is
	// free.
	mu          sync.Mutex
	ids         process.IDs
	byRequestID map[string]string

	// listBound is the most records one call of List looks at. It is
	// maxListedRecords, and lower only in tests.
	listBound int
}

// New returns a tracker for the processes in the store. It reads the records
// that are already there, so that a request repeated after an agent restart
// is still recognized, and it settles every process that an earlier agent
// left unfinished: one whose runner is alive is picked up, and every other
// one gets its outcome.
func New(opts Options) (*Tracker, error) {
	t := &Tracker{
		store:         opts.Store,
		log:           opts.Log,
		runnerCommand: opts.RunnerCommand,
		bootID:        opts.BootID,
		maxAge:        opts.MaxAge,
		changes:       newChanges(),
		byRequestID:   map[string]string{},
		listBound:     maxListedRecords,
	}
	if err := t.startIDsAfterStore(); err != nil {
		return nil, err
	}
	known, err := t.store.All(t.reportUnreadable)
	if err != nil {
		return nil, err
	}
	for _, p := range known {
		if p.RequestID != "" {
			t.byRequestID[p.RequestID] = p.ID
		}
		t.pickUp(p)
	}
	return t, nil
}

// startIDsAfterStore makes every ID this tracker gives sort after every
// process directory in the store. The time part of an ID comes from the
// clock, and an agent can start with its clock behind the newest ID there
// (ADR 0039). A new process would otherwise sort before older ones: the list
// would no longer be oldest first, and a client that goes on after the
// newest ID it knows would never be shown it. Every name with the form of
// an ID counts, also one whose records cannot be read, because the list
// goes by the names.
func (t *Tracker) startIDsAfterStore() error {
	ids, err := t.store.IDs()
	if err != nil {
		return err
	}
	if len(ids) > 0 {
		t.ids.StartAfter(ids[len(ids)-1])
	}
	return nil
}

func (t *Tracker) reportUnreadable(id string, err error) {
	t.log.Warn("the records of a process cannot be read", "process_id", id, "error", err.Error())
}

// Get returns the process with the given ID, or process.ErrNotFound.
func (t *Tracker) Get(id string) (*process.Process, error) {
	return t.current(id)
}

// current returns the process as it is now, after making sure that a
// process which is not finished still has its runner.
func (t *Tracker) current(id string) (*process.Process, error) {
	p, err := t.store.Load(id)
	if err != nil {
		return nil, err
	}
	return t.settled(p), nil
}
