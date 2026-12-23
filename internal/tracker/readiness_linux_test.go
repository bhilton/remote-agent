package tracker

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAdmissionCleanupPrecedence(t *testing.T) {
	f := newFixture(t)
	p := f.finishedWithRequestID("existing")
	marker := filepath.Join(f.root, p.ID, "cgroup.pending")
	if err := os.WriteFile(marker, nil, 0600); err != nil {
		t.Fatal(err)
	}
	g := fixtureWith(t, f.root, func(opts *Options) { opts.ContainmentAvailable = false })
	if g.CleanupReady() {
		t.Fatal("missed pending marker")
	}
	before := g.ids
	request := standIn("exit:1")
	request.RequestID = "existing"
	if _, _, err := g.Start(request); !errors.Is(err, ErrRequestIDReused) {
		t.Fatal(err)
	}
	request.RequestID = "fresh"
	if _, _, err := g.Start(request); !errors.Is(err, ErrContainmentUnavailable) {
		t.Fatal(err)
	}
	g.containmentAvailable = true
	request.ExpectedInstanceID = "other"
	if _, _, err := g.Start(request); !errors.Is(err, ErrAgentInstanceChanged) {
		t.Fatal(err)
	}
	request.ExpectedInstanceID = g.instanceID
	for _, key := range []string{"", "fresh"} {
		request.RequestID = key
		if _, created, err := g.Start(request); created || !errors.Is(err, ErrCleanupBlocked) {
			t.Fatalf("created %t error %v", created, err)
		}
	}
	if g.ids != before || g.byRequestID["fresh"] != "" {
		t.Fatal("blocked work consumed an ID")
	}
	if err := os.Rename(marker, filepath.Join(f.root, p.ID, "cgroup.confirmed")); err != nil {
		t.Fatal(err)
	}
	if !g.CleanupReady() {
		t.Fatal("still blocked after repair")
	}
	if got := g.log.String(); strings.Count(got, "new commands blocked") != 1 || strings.Count(got, "cleanup permits") != 1 || !strings.Contains(got, p.ID) {
		t.Fatal(got)
	}
	g.start(request)
}

func TestReadinessInventoryRepair(t *testing.T) {
	f := newFixture(t)
	registry := f.store.CgroupsDir()
	if err := os.WriteFile(registry, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if f.CleanupReady() {
		t.Fatal("accepted failed inventory")
	}
	if err := os.Remove(registry); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(registry, 0700); err != nil {
		t.Fatal(err)
	}
	owner := filepath.Join(registry, leftID+".json")
	if err := os.WriteFile(owner, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if f.CleanupReady() {
		t.Fatal("missed damaged orphan after inventory repair")
	}
	if err := os.Remove(owner); err != nil {
		t.Fatal(err)
	}
	if !f.CleanupReady() {
		t.Fatal("repair not observed")
	}
}

func TestReadinessBeforePublication(t *testing.T) {
	root := storeRoot(t)
	dir := left(t, root, "boot", false)
	unlock, err := dir.LockRunner()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	for _, damaged := range []bool{false, true} {
		if damaged {
			if err := os.WriteFile(filepath.Join(string(dir), "request.json"), nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
		f := fixtureWith(t, root, bootedAs("boot"))
		if busy, _, err := f.activity(); !busy || err != nil {
			t.Fatalf("before publication: busy %t err %v", busy, err)
		}
		marker := filepath.Join(string(dir), "cgroup.pending")
		if err := os.WriteFile(marker, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if f.CleanupReady() {
			t.Fatal("missed inherited launch after publication")
		}
		if damaged {
			if _, _, err := f.Start(standIn("exit:1")); !errors.Is(err, ErrRequestIndexIncomplete) {
				t.Fatal(err)
			}
		}
		if err := os.Remove(marker); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReadinessExcludesSettlement(t *testing.T) {
	f := newFixture(t)
	p := f.finishedWithRequestID("settled")
	unlock, err := f.lockForSettlement(f.store.Dir(p.ID))
	if err != nil {
		t.Fatal(err)
	}
	checked := make(chan bool, 1)
	go func() { checked <- f.CleanupReady() }()
	select {
	case <-checked:
		unlock()
		t.Fatal("readiness could observe an agent-held lock")
	case <-time.After(20 * time.Millisecond):
	}
	unlock()
	if !<-checked {
		t.Fatal("finished process blocks admission")
	}
	if busy, _, err := f.activity(); busy || err != nil {
		t.Fatalf("expected idle: %t %v", busy, err)
	}
}

func TestReadinessDuringExpiry(t *testing.T) {
	f := fixtureWith(t, storeRoot(t), func(o *Options) { o.MaxAge = time.Hour })
	p := f.finishedWithRequestID("pending")
	path := filepath.Join(f.root, p.ID, "cgroup.pending")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Go(func() { f.RemoveExpired(time.Now().Add(2 * time.Hour)) })
	wg.Go(func() {
		if err := f.Delete(p.ID); !errors.Is(err, ErrCleanupUnconfirmed) {
			t.Errorf("delete: %v", err)
		}
	})
	wg.Go(func() {
		if _, _, err := f.Start(standIn("exit:1")); !errors.Is(err, ErrCleanupBlocked) {
			t.Errorf("anonymous admission: %v", err)
		}
	})
	wg.Go(func() {
		req := standIn("exit:0")
		req.RequestID = "pending"
		if got, created, err := f.Start(req); err != nil || created || got.ID != p.ID {
			t.Errorf("repeat: %+v %t %v", got, created, err)
		}
	})
	wg.Wait()
	if f.CleanupReady() {
		t.Fatal("lost pending evidence")
	}
}
