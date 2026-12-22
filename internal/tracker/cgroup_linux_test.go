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
	f.collectCgroups(nil)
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
	group.Go(func() { f.collectCgroups(nil) })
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

func TestRecoveryBackoff(t *testing.T) {
	var a attempt
	start := time.Now()
	for _, seconds := range []int{1, 2, 4, 8, 16, 32, 60, 60} {
		a = a.retry(start, 0, os.ErrPermission)
		if got := a.due.Sub(start); got != time.Duration(seconds)*time.Second {
			t.Fatalf("retry delay %v, want %d seconds", got, seconds)
		}
	}
	for _, err := range []error{nil, process.ErrLocked} {
		if got := a.retry(start, time.Second, err); got.backoff != 0 || got.due.Sub(start) != time.Second {
			t.Errorf("poll after %v: %+v", err, got)
		}
	}
}

func TestSettlementDoesNotCreateMissingCgroupLock(t *testing.T) {
	f := newFixture(t)
	dir := f.store.Dir("01ARYZ6S410000000000000001")
	if err := os.MkdirAll(string(dir), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(string(dir), "cgroup.pending"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if unlock, err := settlementLock(dir); err == nil {
		unlock()
		t.Fatal("accepted missing lock")
	}
	if _, err := os.Stat(filepath.Join(string(dir), "runner.lock")); !os.IsNotExist(err) {
		t.Fatalf("recreated missing lock: %v", err)
	}
}

func TestRecoverySettlesInheritedRunnerBeforePublication(t *testing.T) {
	root := storeRoot(t)
	dir := left(t, root, "boot", false)
	unlock, err := dir.LockRunner()
	if err != nil {
		t.Fatal(err)
	}
	f := fixtureWith(t, root, bootedAs("boot"))
	stop := f.StartRecovery(t.Context())
	defer stop()
	if dir.HasVerdict() {
		t.Fatal("settled a live inherited runner")
	}
	unlock()
	for deadline := time.Now().Add(5 * time.Second); !dir.HasVerdict(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no verdict without an API read")
		}
	}
	p, err := dir.Load()
	if err != nil || p.Outcome != process.OutcomeInterrupted {
		t.Fatalf("outcome: %+v, %v", p, err)
	}
}

func TestRecoveryDistinguishesMissingAndHeldLocks(t *testing.T) {
	root := storeRoot(t)
	dir := left(t, root, "boot", true)
	unlock, err := dir.LockRunner()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if err := os.WriteFile(filepath.Join(string(dir), "cgroup.pending"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	f := fixtureWith(t, root, bootedAs("boot"))
	a := attempt{needsSettlement: true}
	if _, err := f.recoverGroup(leftID, &a); !errors.Is(err, process.ErrLocked) {
		t.Fatalf("held lock: %v", err)
	}
	if err := os.Remove(filepath.Join(string(dir), "runner.lock")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.recoverGroup(leftID, &a); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing lock: %v", err)
	}
	if p, err := f.Get(leftID); err != nil || p.Finished() || dir.HasVerdict() {
		t.Fatalf("read after lock loss: %+v, %v", p, err)
	}
}

func TestCleanupGuardsWithdrawal(t *testing.T) {
	for _, kind := range []string{"conflict", "symlink", "nonempty"} {
		t.Run(kind, func(t *testing.T) {
			f := fixtureWith(t, storeRoot(t), func(o *Options) { o.MaxAge = time.Hour })
			p := f.waitFinished(f.finishedWithRequestID("retained").ID)
			if got := f.Cleanup(p); got != "" {
				t.Fatalf("ordinary process: %q", got)
			}
			dir := string(f.store.Dir(p.ID))
			confirmed, released := filepath.Join(dir, "cgroup.confirmed"), filepath.Join(dir, "cgroup.released")
			var err error
			switch kind {
			case "conflict":
				if err := os.WriteFile(confirmed, nil, 0600); err != nil {
					t.Fatal(err)
				}
				err = os.WriteFile(released, nil, 0600)
			case "symlink":
				err = os.Symlink(filepath.Join(dir, "runner.lock"), released)
			case "nonempty":
				err = os.WriteFile(released, []byte("invalid"), 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := f.Cleanup(&process.Process{ID: p.ID, State: process.StateRunning}); got != "" {
				t.Fatalf("running: %q", got)
			}
			if got := f.Cleanup(p); got != "unconfirmed" {
				t.Fatalf("invalid marker: %q", got)
			}
			f.RemoveExpired(p.FinishedAt.Add(2 * time.Hour))
			if err := f.Delete(p.ID); !errors.Is(err, ErrCleanupUnconfirmed) {
				t.Fatalf("delete: %v", err)
			}
			if err := os.Remove(released); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(confirmed, nil, 0600); err != nil {
				t.Fatal(err)
			}
			if got := f.Cleanup(p); got != "confirmed" {
				t.Fatalf("repaired: %q", got)
			}
			f.RemoveExpired(p.FinishedAt.Add(2 * time.Hour))
			if _, err := f.Get(p.ID); !errors.Is(err, process.ErrNotFound) {
				t.Fatalf("expiry: %v", err)
			}
		})
	}
}
