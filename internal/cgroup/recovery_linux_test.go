package cgroup

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/internal/process"
)

func TestRecoveryProgress(t *testing.T) {
	_, path, _ := history(t)
	o := owner{Format: 1, ID: testID, Boot: "linux:11111111-1111-4111-8111-111111111111", Parent: mount + "/test", Device: 1, ParentInode: 2, GroupInode: 3, State: managed}
	if err := o.write(path); err != nil {
		t.Fatal(err)
	}
	reload := func() owner {
		got, err := readOwner(path, testID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	group, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer group.Close()
	if err := os.WriteFile(filepath.Join(group.Name(), "cgroup.procs"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	const grace = time.Hour
	before, err := monotonic()
	if err != nil {
		t.Fatal(err)
	}
	if delay, err := o.stop(path, group, grace, false); err != nil || delay != time.Second {
		t.Fatalf("early drain check: %v %v", delay, err)
	}
	o = reload()
	if o.Deadline < before+int64(grace) || o.Force {
		t.Fatalf("short grace: %+v", o)
	}
	if _, err := o.stop(path, group, grace, false); err != nil || reload().Deadline != o.Deadline {
		t.Fatalf("restart renewed grace: %v", err)
	}
	o.Deadline = 1
	if _, err := o.stop(path, group, grace, false); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing kill file: %v", err)
	}
	o = reload()
	if !o.Force {
		t.Fatal("force intent lost after failed kill")
	}
	kill := filepath.Join(group.Name(), "cgroup.kill")
	if err := os.WriteFile(kill, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := o.stop(path, group, grace, false); err == nil {
		t.Fatal("treated repeated force as drain")
	}
	if got, err := os.ReadFile(kill); err != nil || string(got) != "1" {
		t.Fatalf("force retry: %q %v", got, err)
	}
}

func TestRecoverySkipsGrace(t *testing.T) {
	for _, killed := range []bool{false, true} {
		_, path, _ := history(t)
		group, err := os.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		defer group.Close()
		grace := time.Duration(0)
		if killed {
			grace = time.Hour
		}
		o := owner{Format: 1, ID: testID, Boot: "linux:11111111-1111-4111-8111-111111111111", Parent: mount + "/test", Device: 1, ParentInode: 2, GroupInode: 3, State: managed}
		if _, err := o.stop(path, group, grace, killed); err == nil {
			t.Fatal("missing kill file accepted")
		}
		if got, err := readOwner(path, testID); err != nil || !got.Force || got.Deadline != 0 {
			t.Fatalf("killed=%v: %+v %v", killed, got, err)
		}
	}
}

func TestFailedReleaseNeverForces(t *testing.T) {
	req := &process.Request{Argv: []string{"prog"}, LeftoverChildren: process.LeftoverKeep}
	if err := req.Normalize(); err != nil {
		t.Fatal(err)
	}
	dir, err := process.NewStore(filepath.Join(t.TempDir(), "processes")).Create(testID, req, time.Now(), "")
	if err != nil {
		t.Fatal(err)
	}
	journal, err := process.OpenJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	if err := journal.Append(process.Exited(time.Now(), 0)); err != nil {
		t.Fatal(err)
	}
	keep, grace := true, int64(process.DefaultGraceSeconds)
	o := owner{State: managed, Keep: &keep, Grace: &grace}
	path := ownerPath(dir, testID)
	// The missing owner directory makes release fail. A retry should still
	// classify the exit as release, without touching the signal descriptor.
	if _, err := o.act(dir, path, nil, true); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("release failure: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := o.act(dir, path, nil, true); err != nil {
		t.Fatal(err)
	}
}
