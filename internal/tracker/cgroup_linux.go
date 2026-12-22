package tracker

import (
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/bhilton/remote-agent/internal/cgroup"
	"github.com/bhilton/remote-agent/internal/process"
)

// CollectCgroups retries housekeeping for groups that can outlive history,
// even if age expiry is disabled or the new agent uses process groups.
func (t *Tracker) CollectCgroups() {
	t.collectCgroups(nil)
}

func (t *Tracker) collectCgroups(startup []string) {
	// Check for missing owners at startup too. Later passes only need the
	// outstanding owners. Both removal paths independently check the marker.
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
	unlock, err := t.checkCgroup(id, false)
	if err == nil {
		unlock()
	} else if !errors.Is(err, process.ErrLocked) {
		t.log.Warn("cannot reconcile cgroup", "process_id", id, "error", err.Error())
	}
}

// checkCgroup serializes release and reclamation with withdrawal. It returns
// the locks to the caller so history cannot disappear during a handoff.
func (t *Tracker) checkCgroup(id string, removing bool) (func(), error) {
	t.cgroupMu.Lock()
	dir := t.store.Dir(id)
	pending, err := cgroup.Pending(dir)
	if err != nil || !pending {
		t.cgroupMu.Unlock()
		return func() {}, err
	}
	// A missing lock target alone cannot establish that history was
	// withdrawn. Only collect without a lock if the directory is gone.
	if _, err := os.Lstat(string(dir)); errors.Is(err, os.ErrNotExist) {
		defer t.cgroupMu.Unlock()
		if removing {
			return nil, process.ErrNotFound
		}
		return func() {}, cgroup.Reconcile(dir, false)
	}
	unlock, err := dir.LockRunner()
	if err != nil {
		t.cgroupMu.Unlock()
		return nil, err
	}
	release := func() {
		unlock()
		t.cgroupMu.Unlock()
	}
	if err := cgroup.Reconcile(dir, true); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

func (t *Tracker) guardWithdrawal(id string) (func(), error) {
	unlock, err := t.checkCgroup(id, true)
	if err != nil && !errors.Is(err, process.ErrNotFound) {
		return nil, fmt.Errorf("%w: %v", ErrCleanupUnconfirmed, err)
	}
	return unlock, err
}
