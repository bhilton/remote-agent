// Package tracker is the agent's side of tracked processes. It records a
// request, starts the runner that owns the process (ADR 0009), and answers
// questions about processes from their records on disk.
//
// The tracker reads process state from disk. It remembers the request ID
// index, records protected by startup recovery and which runners this
// agent started and is therefore told about when they end.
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

// ErrRequestIndexIncomplete prevents launching work that may already have run.
var ErrRequestIndexIncomplete = errors.New("request index incomplete")

// ErrAgentInstanceChanged refuses new work addressed to another serving instance.
var ErrAgentInstanceChanged = errors.New("agent instance changed")

// ErrContainmentUnavailable prevents new launches after a failed startup check.
var ErrContainmentUnavailable = errors.New("process containment unavailable")

// ErrProcessRecordUnresolved protects evidence needed to reconcile earlier starts.
var ErrProcessRecordUnresolved = errors.New("unresolved process record")

// ErrCleanupUnconfirmed protects evidence until cgroup work has ended or been released.
var ErrCleanupUnconfirmed = errors.New("cgroup cleanup or release is unconfirmed")

// ErrCleanupBlocked refuses new work while abandoned commands may remain.
var ErrCleanupBlocked = errors.New("process cleanup is unconfirmed")

// Options are what a Tracker is built from.
type Options struct {
	// Store holds the records.
	Store *process.Store
	// Log is the agent's log.
	Log *slog.Logger
	// RunnerCommand returns the command that runs the runner role for the
	// process in dir. It is called once for each attempt to start a runner.
	RunnerCommand func(dir process.Dir) *exec.Cmd
	// ContainmentAvailable records the startup check for new launches (ADR 0051).
	ContainmentAvailable bool
	// InstanceID identifies the serving lifetime reported on GET /v1/agent.
	InstanceID string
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
	store                *process.Store
	log                  *slog.Logger
	runnerCommand        func(process.Dir) *exec.Cmd
	containmentAvailable bool
	instanceID           string
	bootID               string
	maxAge               time.Duration
	changes              *changes
	warnAboutJob         sync.Once
	warnAboutLock        sync.Once

	// Fixed at startup. A successful reread cannot repair the index or
	// make it safe to discard evidence of an earlier launch (ADR 0027).
	protected map[string]bool

	// stopMu makes asking for a stop one step: looking whether a request
	// is there and writing one.
	stopMu sync.Mutex

	// Take mu first when both are needed. Exclude agent-held runner locks
	// from liveness probes, including settlement and withdrawal.
	cgroupMu sync.Mutex
	recovery recoveryQueue
	cleanup  cleanupState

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

// New returns a tracker for the processes in the store. It recovers
// request IDs from the request records and settles each readable process
// left unfinished by an earlier agent. It picks up live runners and gives
// the others an outcome.
func New(opts Options) (*Tracker, error) {
	if opts.InstanceID == "" {
		return nil, errors.New("a serving instance ID is required")
	}
	t := &Tracker{
		instanceID:           opts.InstanceID,
		store:                opts.Store,
		log:                  opts.Log,
		runnerCommand:        opts.RunnerCommand,
		containmentAvailable: opts.ContainmentAvailable,
		bootID:               opts.BootID,
		maxAge:               opts.MaxAge,
		changes:              newChanges(),
		byRequestID:          map[string]string{},
		protected:            map[string]bool{},
		listBound:            maxListedRecords,
	}
	t.recovery.init()
	t.store.RemoveAbandoned(func(name string, err error) {
		t.log.Warn("could not clean abandoned process creation", "directory", name, "error", err.Error())
	})
	ids, err := t.store.IDs()
	if err != nil {
		return nil, err
	}
	// Even directories with missing records count for ordering. A
	// clock set back must not put new processes behind a list cursor (ADR 0039).
	if len(ids) > 0 {
		t.ids.StartAfter(ids[len(ids)-1])
	}
	ambiguous := map[string]bool{}
	for _, id := range ids {
		t.recoverProcess(id, ambiguous)
	}
	if !t.RequestIndexComplete() {
		t.log.Error("new commands disabled until request records are repaired and the agent restarts", "protected_processes", len(t.protected))
	}
	t.collectCgroups(ids)
	return t, nil
}

// ContainmentAvailable reports whether the startup check passed.
func (t *Tracker) ContainmentAvailable() bool { return t.containmentAvailable }

// RequestIndexComplete reports whether startup accounted for every request identity.
func (t *Tracker) RequestIndexComplete() bool {
	return len(t.protected) == 0
}

func (t *Tracker) recoverProcess(id string, ambiguous map[string]bool) {
	dir := t.store.Dir(id)
	request, err := dir.ReadRequest()
	// A command may have run even if the execution details or journal
	// cannot be read. Reserve any verified identity first (ADR 0027).
	if request == nil {
		t.protected[id] = true
		// Operators need the cause of disabled starts even at error level.
		t.log.Error("the records of a process cannot be read", "process_id", id, "error", err.Error())
		return
	}
	if key := request.RequestID; key != "" {
		if first, found := t.byRequestID[key]; found {
			t.protectDuplicate(first)
			delete(t.byRequestID, key)
			// A third claimant must not put this ID back in the index.
			ambiguous[key] = true
		}
		if ambiguous[key] {
			t.protectDuplicate(id)
		} else {
			t.byRequestID[key] = id
		}
	}
	if err != nil {
		t.reportUnreadable(id, err)
		return
	}
	p, err := dir.LoadFromRequest(request)
	if err != nil {
		t.reportUnreadable(id, err)
		return
	}
	t.pickUp(p)
}

func (t *Tracker) protectDuplicate(id string) {
	t.protected[id] = true
	t.log.Error("duplicate request ID", "process_id", id)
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
	return t.settled(p)
}
