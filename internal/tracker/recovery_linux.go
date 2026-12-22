package tracker

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/bhilton/remote-agent/internal/cgroup"
	"github.com/bhilton/remote-agent/internal/process"
)

// Reapers only enqueue. Neither grace nor a slow filesystem delays them.
type recoveryQueue struct {
	mu      sync.Mutex
	pending map[string]bool
	wake    chan struct{}
}

func (q *recoveryQueue) init() {
	q.pending = make(map[string]bool)
	q.wake = make(chan struct{}, 1)
}

func (q *recoveryQueue) add(id string, needsSettlement bool) {
	q.mu.Lock()
	q.pending[id] = q.pending[id] || needsSettlement
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

type attempt struct {
	needsSettlement bool
	due             time.Time
	backoff         time.Duration
}

func (a attempt) retry(now time.Time, delay time.Duration, err error) attempt {
	previous := a.backoff
	a.backoff = 0
	if errors.Is(err, process.ErrLocked) {
		delay = time.Second
	} else if err != nil {
		delay = min(time.Minute, max(time.Second, 2*previous))
		a.backoff = delay
	}
	a.due = now.Add(delay)
	return a
}

// StartRecovery starts the single recovery coordinator. The agent must
// call the returned function before releasing exclusive state ownership.
func (t *Tracker) StartRecovery(ctx context.Context) func() {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); t.recoverGroups(ctx) }()
	return func() { cancel(); <-done }
}

func (t *Tracker) recoverGroups(ctx context.Context) {
	sweep := time.NewTicker(time.Minute)
	defer sweep.Stop()
	q := &t.recovery
	scheduled := map[string]attempt{}
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-sweep.C:
			ids, err := cgroup.IDs(t.store.CgroupsDir())
			if err != nil {
				t.log.Warn("cannot list cgroup owners", "error", err)
			}
			for _, id := range ids {
				if _, ok := scheduled[id]; !ok && !t.changes.owns(id) {
					scheduled[id] = attempt{needsSettlement: true}
				}
			}
		case <-q.wake:
			q.mu.Lock()
			for id, needsSettlement := range q.pending {
				scheduled[id] = attempt{needsSettlement: needsSettlement}
			}
			clear(q.pending)
			q.mu.Unlock()
		case <-timer.C:
		}
		next := time.Now().Add(time.Minute)
		for id, a := range scheduled {
			if ctx.Err() != nil {
				return
			}
			if !time.Now().Before(a.due) {
				delay, err := t.recoverGroup(id, &a)
				if err == nil && delay == 0 {
					delete(scheduled, id)
					continue
				}
				if err != nil && !errors.Is(err, process.ErrLocked) {
					t.log.Warn("cannot recover cgroup", "process_id", id, "error", err)
				}
				a = a.retry(time.Now(), delay, err)
				scheduled[id] = a
			}
			if a.due.Before(next) {
				next = a.due
			}
		}
		timer.Reset(time.Until(next))
	}
}

func (t *Tracker) recoverGroup(id string, a *attempt) (time.Duration, error) {
	if t.changes.owns(id) {
		return 0, nil
	}
	// Startup can find a locked runner before it has published ownership.
	// Settle it on loss even when the command group already drained.
	if a.needsSettlement {
		p, err := t.store.Load(id)
		if err == nil && !p.Finished() {
			_, err = t.settle(p, true)
		}
		if err != nil && !errors.Is(err, process.ErrNotFound) {
			return 0, err
		}
		a.needsSettlement = false
	}
	unlock, delay, err := t.checkCgroup(id, cgroupRecovery)
	if err == nil {
		unlock()
	}
	return delay, err
}
