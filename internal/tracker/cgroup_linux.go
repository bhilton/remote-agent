package tracker

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/bhilton/remote-agent/internal/cgroup"
	"github.com/bhilton/remote-agent/internal/process"
)

type cgroupOperation uint8

const (
	cgroupStartup cgroupOperation = iota
	cgroupRecovery
	cgroupWithdrawal
)

func (t *Tracker) collectCgroups(startup []string) {
	// Check for missing owners at startup too. Later passes only need the
	// outstanding owners. Both removal paths independently check the marker.
	if t.cleanup.candidates == nil {
		t.cleanup.candidates = make(map[string]bool)
	}
	for _, id := range startup {
		t.reconcileCgroup(id)
	}
	ids, err := cgroup.IDs(t.store.CgroupsDir())
	if err != nil {
		t.log.Warn("cannot list cgroup owners", "error", err.Error())
	}
	for _, id := range ids {
		if _, found := slices.BinarySearch(startup, id); found || t.changes.owns(id) {
			continue
		}
		t.reconcileCgroup(id)
	}
}

func (t *Tracker) reconcileCgroup(id string) {
	unlock, _, err := t.checkCgroup(id, cgroupStartup)
	if err != nil {
		t.recovery.add(id, true)
	}
	if err == nil {
		unlock()
	} else if !errors.Is(err, process.ErrLocked) {
		t.log.Warn("cannot reconcile cgroup", "process_id", id, "error", err.Error())
	}
	// Even unreadable history may have a runner about to publish ownership.
	t.cgroupMu.Lock()
	t.assess(id, new(cgroup.Assessment))
	t.cgroupMu.Unlock()
}

// checkCgroup serializes release and reclamation with withdrawal. It returns
// the locks to the caller so history cannot disappear during a handoff.
func (t *Tracker) checkCgroup(id string, op cgroupOperation) (func(), time.Duration, error) {
	t.cgroupMu.Lock()
	dir := t.store.Dir(id)
	pending, err := cgroup.Pending(dir)
	if err != nil || !pending {
		t.cgroupMu.Unlock()
		return func() {}, 0, err
	}
	// A missing lock target alone cannot establish that history was
	// withdrawn. Only collect without a lock if the directory is gone.
	if _, err := os.Lstat(string(dir)); errors.Is(err, os.ErrNotExist) {
		defer t.cgroupMu.Unlock()
		if op == cgroupWithdrawal {
			return nil, 0, process.ErrNotFound
		}
		result, err := cgroup.Reconcile(dir, nil, op == cgroupRecovery)
		return func() {}, result.Delay, err
	}
	lock, err := dir.RunnerLock(false)
	if err != nil {
		t.cgroupMu.Unlock()
		return nil, 0, err
	}
	release := func() {
		lock.Close()
		t.cgroupMu.Unlock()
	}
	result, err := cgroup.Reconcile(dir, lock, op == cgroupRecovery)
	if err != nil {
		release()
		return nil, 0, err
	}
	if op == cgroupWithdrawal && result.Disposition != cgroup.Confirmed && result.Disposition != cgroup.Released {
		release()
		return nil, 0, errors.New("cgroup cleanup still pending")
	}
	return release, result.Delay, nil
}

func (t *Tracker) guardWithdrawal(id string) (func(), error) {
	unlock, _, err := t.checkCgroup(id, cgroupWithdrawal)
	if err != nil && !errors.Is(err, process.ErrNotFound) {
		return nil, fmt.Errorf("%w: %v", ErrCleanupUnconfirmed, err)
	}
	return unlock, err
}

func settlementLock(dir process.Dir) (func(), error) {
	pending, err := cgroup.Pending(dir)
	if err != nil {
		return nil, err
	}
	lock, err := dir.RunnerLock(!pending)
	if err != nil {
		return nil, err
	}
	// Ownership can appear between the initial lookup and taking the lock.
	if !pending {
		pending, err = cgroup.Pending(dir)
	}
	if err == nil && pending {
		err = cgroup.CheckLock(dir, lock)
	}
	if err != nil {
		lock.Close()
		return nil, err
	}
	return func() { lock.Close() }, nil
}

// Cleanup reads the current disposition only when serving a finished process.
func (t *Tracker) Cleanup(p *process.Process) string {
	if !p.Finished() {
		return ""
	}
	return string(cgroup.Report(t.store.Dir(p.ID)))
}
