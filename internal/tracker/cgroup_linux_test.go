package tracker

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/internal/process"
)

func TestMissingOwnerProtectsHistory(t *testing.T) {
	f := newFixture(t)
	p := f.finishedWithRequestID("guarded")
	marker := filepath.Join(f.root, p.ID, "cgroup.pending")
	if err := os.WriteFile(marker, nil, 0600); err != nil {
		t.Fatal(err)
	}
	g := fixtureWith(t, f.root, func(o *Options) { o.MaxAge = time.Hour })
	g.RemoveExpired(time.Now().Add(2 * time.Hour))
	if err := g.Delete(p.ID); !errors.Is(err, ErrCleanupUnconfirmed) {
		t.Fatalf("delete: %v", err)
	}
	req := standIn("exit:0")
	req.RequestID = "guarded"
	if got, created, err := g.Start(req); err != nil || created || got.ID != p.ID {
		t.Fatalf("repeat: %v, %v, %v", got, created, err)
	}
}

// A prior boot permits reclamation without a real delegation. Holding the
// runner lock must still prevent even this cleanup and any withdrawal.
func TestOwnershipAcrossCollectionAndRemoval(t *testing.T) {
	f := newFixture(t)
	p := f.finishedWithRequestID("cleanup")
	dir := f.store.Dir(p.ID)
	if err := os.MkdirAll(f.store.CgroupsDir(), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(f.store.CgroupsDir(), p.ID+".json")
	record := fmt.Sprintf(`{"format":1,"process_id":%q,"state":"managed","boot_id":"linux:11111111-1111-4111-8111-111111111111","device":2,"parent_inode":3,"group_inode":4,"parent":"/sys/fs/cgroup/example"}`, p.ID)
	// Waiters wake before the reaper collects groups. Hold the lock from
	// publication through inspection so it cannot reclaim this fixture.
	unlock, err := dir.LockRunner()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(record), 0600); err != nil {
		unlock()
		t.Fatal(err)
	}
	f.CollectCgroups()
	if release, err := f.guardWithdrawal(p.ID); !errors.Is(err, ErrCleanupUnconfirmed) {
		if release != nil {
			release()
		}
		t.Errorf("guard while locked: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Error(err)
	}
	unlock()
	var group sync.WaitGroup
	group.Go(f.CollectCgroups)
	group.Go(func() {
		if err := f.Delete(p.ID); err != nil {
			t.Errorf("delete: %v", err)
		}
	})
	group.Wait()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("owner: %v", err)
	}
	if _, err := f.Get(p.ID); !errors.Is(err, process.ErrNotFound) {
		t.Errorf("history: %v", err)
	}
}

func TestReapAnnouncesExitBeforeCollection(t *testing.T) {
	f := newFixture(t)
	hold := f.gate()
	p := f.start(standIn(hold.await()))
	f.waitRunning(p.ID)
	changed, owned := f.changes.next(p.ID)
	if !owned {
		t.Fatal("expected a runner owned by this agent")
	}
	f.cgroupMu.Lock()
	defer f.cgroupMu.Unlock()
	hold.open()
	select {
	case <-changed:
	case <-time.After(5 * time.Second):
		t.Fatal("runner exit notification blocked on unrelated cgroup collection")
	}
}
