package cgroup

import (
	"encoding/json/v2"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/internal/boot"
	"github.com/bhilton/remote-agent/internal/process"
	"golang.org/x/sys/unix"
)

const testID = "01ARYZ6S410000000000000001"

func history(t *testing.T) (process.Dir, string, string) {
	t.Helper()
	dir := process.Dir(filepath.Join(t.TempDir(), "processes", testID))
	path, marker := paths(dir, testID)
	for _, name := range []string{string(dir), filepath.Dir(path)} {
		if err := os.MkdirAll(name, 0700); err != nil {
			t.Fatal(err)
		}
	}
	return dir, path, marker
}

func TestOwnership(t *testing.T) {
	dir, path, marker := history(t)
	lock, err := dir.RunnerLock(true)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	o := owner{Format: 1, ID: testID, Boot: "linux:11111111-1111-4111-8111-111111111111", Parent: mount + "/test", Device: 20, ParentInode: 10, GroupInode: 11, State: managed}
	if err := o.write(path); err != nil {
		t.Fatal(err)
	}
	if err := o.write(path); !errors.Is(err, os.ErrExist) {
		t.Fatalf("collision: %v", err)
	}
	if ok, err := Pending(dir); !ok || err != nil {
		t.Fatalf("owner alone: %v, %v", ok, err)
	}
	if ids, err := IDs(filepath.Dir(path)); err != nil || len(ids) != 1 || ids[0] != testID {
		t.Fatalf("owners: %v, %v", ids, err)
	}
	if err := os.WriteFile(marker, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if ok, err := Pending(dir); !ok || err != nil {
		t.Fatalf("marker alone: %v, %v", ok, err)
	}
	if _, err := Reconcile(dir, lock, false); err == nil {
		t.Fatal("missing owner accepted")
	}
	for _, mutate := range []func(*owner){
		func(o *owner) { o.Boot = "linux:damaged" },
		func(o *owner) { o.Format++ },
		func(o *owner) { o.Parent = mount + "/../test" },
		func(o *owner) { o.ID = "01ARYZ6S410000000000000002" },
		func(o *owner) { o.State = "unknown" },
		func(o *owner) { o.ParentInode = 0 },
	} {
		bad := o
		mutate(&bad)
		if err := bad.write(path); err != nil {
			t.Fatal(err)
		}
		if _, err := Reconcile(dir, lock, false); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if err := o.write(path); err != nil {
		t.Fatal(err)
	}
	if _, err := Reconcile(dir, nil, false); err != nil {
		t.Fatal(err)
	}
	if ok, err := Pending(dir); ok || err != nil {
		t.Fatalf("old boot: %v, %v", ok, err)
	}
}

func TestDuplicateOwnershipFields(t *testing.T) {
	dir, path, _ := history(t)
	for _, duplicate := range []string{`"state":"managed"`, `"boot_id":"linux:damaged"`} {
		data := `{"format":1,"process_id":"` + testID + `",` + duplicate + `,"state":"released","boot_id":"linux:11111111-1111-4111-8111-111111111111","parent":"/sys/fs/cgroup/example","device":1,"parent_inode":2,"group_inode":3}`
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Reconcile(dir, nil, false); err == nil {
			t.Errorf("accepted duplicate %s", duplicate)
		}
	}
}

func TestMissingDelegation(t *testing.T) {
	dir, path, _ := history(t)
	id, err := boot.ID()
	if err != nil {
		t.Fatal(err)
	}
	o := owner{Format: 1, ID: testID, Boot: id, Parent: mount + "/missing-" + testID, Device: 20, ParentInode: 10, GroupInode: 11, State: managed}
	lock, err := dir.RunnerLock(true)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	var stat unix.Stat_t
	if err := unix.Fstat(int(lock.Fd()), &stat); err != nil {
		t.Fatal(err)
	}
	o.LockDevice, o.LockInode = stat.Dev, stat.Ino
	if err := o.write(path); err != nil {
		t.Fatal(err)
	}
	if _, err := Reconcile(dir, lock, false); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected missing delegation, got %v", err)
	}
	o.State = released
	if err := o.write(path); err != nil {
		t.Fatal(err)
	}
	if _, err := Reconcile(dir, nil, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("discarded evidence needed for later reclamation")
	}
}

func TestDelegatedOwnership(t *testing.T) {
	if os.Getenv("REMOTE_AGENT_CGROUP") != "1" {
		t.Skip("requires delegated cgroup v2")
	}
	data, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		t.Fatal(err)
	}
	line, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "0::")
	if !ok || !validParent(mount+line) {
		t.Fatal("unexpected delegated path")
	}
	path := filepath.Join(mount, line, "command-"+testID)
	create := func() {
		if err := os.Mkdir(path, 0755); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Remove(path) })
	}
	create()
	group, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer group.Close()
	req := &process.Request{Argv: []string{"prog"}, LeftoverChildren: process.LeftoverKeep}
	if err := req.Normalize(); err != nil {
		t.Fatal(err)
	}
	dir, err := process.NewStore(filepath.Join(t.TempDir(), "processes")).Create(testID, req, time.Now(), "")
	if err != nil {
		t.Fatal(err)
	}
	lock, err := dir.RunnerLock(true)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	request, err := dir.ReadRequest()
	if err != nil {
		t.Fatal(err)
	}
	record, marker := paths(dir, testID)
	if err := os.WriteFile(marker, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := Publish(dir, group, lock, request); !errors.Is(err, os.ErrExist) {
		t.Fatalf("marker collision: %v", err)
	}
	// A confirmed empty group can outlive history if its first removal
	// failed. The next sweep must reclaim it without recreating the lock.
	withdrawn := string(dir) + ".removing"
	if err := os.Rename(string(dir), withdrawn); err != nil {
		t.Fatal(err)
	}
	if _, err := Reconcile(dir, nil, true); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(withdrawn, string(dir)); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	create()
	if err := Publish(dir, group, lock, request); err == nil {
		t.Fatal("published stale descriptor")
	}
	fresh, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	if err := Publish(dir, fresh, lock, request); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	create()
	if _, err := Reconcile(dir, lock, false); err == nil {
		t.Fatal("replacement accepted")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := Reconcile(dir, lock, false); err != nil {
		t.Fatal(err)
	}
	create()
	g, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	if err := Publish(dir, g, lock, request); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(path, "nested")
	if err := os.Mkdir(nested, 0755); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(nested)
	cmd := exec.Command(os.Args[0], "-test.run=^TestRetainedChild$")
	cmd.Env = append(os.Environ(), "CGROUP_TEST_CHILD=1")
	cmd.SysProcAttr = &unix.SysProcAttr{UseCgroupFD: true, CgroupFD: int(g.Fd())}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
	}()
	if _, err := Reconcile(dir, lock, false); err == nil {
		t.Fatal("populated managed group accepted before ordinary exit")
	}
	j, err := process.OpenJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Append(process.Exited(time.Now(), 4)); err != nil {
		t.Fatal(err)
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Reconcile(dir, nil, false); err == nil {
		t.Fatal("released without the runner lock")
	}
	if _, err := Reconcile(dir, lock, false); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(record)
	var o owner
	if err != nil || json.Unmarshal(data, &o) != nil || o.State != released {
		t.Fatalf("release: %s %v", data, err)
	}
	if err := os.RemoveAll(string(dir)); err != nil {
		t.Fatal(err)
	}
	if _, err := Reconcile(dir, nil, false); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	cmd.Wait()
	for end := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := Reconcile(dir, nil, false); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(record); errors.Is(err, os.ErrNotExist) {
			break
		}
		if time.Now().After(end) {
			t.Fatal("released group never reclaimed")
		}
	}
	for _, name := range []string{string(dir), path} {
		if _, err := os.Stat(name); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected absent %s, got %v", name, err)
		}
	}
}

func TestRetainedChild(t *testing.T) {
	if os.Getenv("CGROUP_TEST_CHILD") == "1" {
		time.Sleep(10 * time.Second)
	}
}
