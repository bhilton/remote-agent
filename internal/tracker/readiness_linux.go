package tracker

import (
	"github.com/bhilton/remote-agent/internal/cgroup"
	"github.com/bhilton/remote-agent/internal/process"
)

type cleanupState struct {
	candidates map[string]bool
	blocked    bool
}

func (t *Tracker) lockForSettlement(dir process.Dir) (func(), error) {
	t.cgroupMu.Lock()
	unlock, err := settlementLock(dir)
	if err != nil {
		t.cgroupMu.Unlock()
		return nil, err
	}
	return func() { unlock(); t.cgroupMu.Unlock() }, nil
}

// Track before the runner can publish and through disown. Only a fresh
// observation can retire a candidate, independently of recovery scheduling.
func (t *Tracker) trackLaunch(id string) {
	t.cgroupMu.Lock()
	defer t.cgroupMu.Unlock()
	t.cleanup.candidates[id] = true
}

func (t *Tracker) assess(id string, assessment *cgroup.Assessment) (bool, error) {
	activity, err := assessment.Assess(t.store.Dir(id))
	if err != nil || activity.Busy || activity.Outstanding {
		t.cleanup.candidates[id] = true
	} else {
		delete(t.cleanup.candidates, id)
	}
	return activity.Busy, err
}

// CleanupReady rechecks outstanding ownership for status and admission.
// Active runners prevent an idle switch but permit concurrent commands.
func (t *Tracker) CleanupReady() bool {
	t.cgroupMu.Lock()
	defer t.cgroupMu.Unlock()
	_, id, err := t.activity()
	if err != nil && !t.cleanup.blocked {
		t.log.Warn("new commands blocked by process cleanup", "process_id", id, "error", err)
	} else if err == nil && t.cleanup.blocked {
		t.log.Info("process cleanup permits new commands")
	}
	t.cleanup.blocked = err != nil
	return err == nil
}

func (t *Tracker) activity() (busy bool, blockedID string, err error) {
	ids, err := cgroup.IDs(t.store.CgroupsDir())
	if err != nil {
		return true, "", err
	}
	for _, id := range ids {
		t.cleanup.candidates[id] = true
	}
	var assessment cgroup.Assessment
	for id := range t.cleanup.candidates {
		active, problem := t.assess(id, &assessment)
		if problem != nil {
			return true, id, problem
		}
		busy = busy || active
	}
	return busy, "", nil
}
