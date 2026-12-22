// Package cgroup records ownership of Linux command groups independently
// of process history and reclaims groups after their last member exits.
package cgroup

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/bhilton/remote-agent/internal/boot"
	"github.com/bhilton/remote-agent/internal/process"
	"github.com/bhilton/remote-agent/internal/state"
	"golang.org/x/sys/unix"
)

const (
	managed  = "managed"
	released = "released"
)

type owner struct {
	Format      int    `json:"format"`
	ID          string `json:"process_id"`
	Boot        string `json:"boot_id"`
	Parent      string `json:"parent"`
	Device      uint64 `json:"device"`
	ParentInode uint64 `json:"parent_inode"`
	GroupInode  uint64 `json:"group_inode"`
	LockDevice  uint64 `json:"lock_device"`
	LockInode   uint64 `json:"lock_inode"`
	Keep        *bool  `json:"keep"`
	Grace       *int64 `json:"grace_seconds"`
	Deadline    int64  `json:"deadline_ns,omitzero"`
	Force       bool   `json:"force,omitzero"`
	State       string `json:"state"`
}

// A damaged boot ID must not be mistaken for proof of a reboot.
var kernelID = regexp.MustCompile(`^linux:[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func (o owner) valid(id string) bool {
	return o.Format == 1 && o.ID == id && process.ValidID(id) && kernelID.MatchString(o.Boot) &&
		validParent(o.Parent) && o.Device != 0 && o.ParentInode != 0 && o.GroupInode != 0 && o.ParentInode != o.GroupInode &&
		(o.State == managed || o.State == released)
}

func paths(dir process.Dir, id string) (path, marker string) {
	return filepath.Join(dir.CgroupsDir(), id+".json"), filepath.Join(string(dir), "cgroup.pending")
}

// IDs lists outstanding owners, including those whose history has expired.
func IDs(root string) ([]string, error) {
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, e := range entries {
		if id, ok := strings.CutSuffix(e.Name(), ".json"); ok && process.ValidID(id) {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// Pending reports whether removal needs an ownership check. Either file
// alone matters after interrupted publication or damage to the state.
func Pending(dir process.Dir) (bool, error) {
	id := filepath.Base(string(dir))
	if !process.ValidID(id) {
		return false, errors.New("invalid cgroup process ID")
	}
	path, marker := paths(dir, id)
	for _, name := range []string{marker, path} {
		if _, err := os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
			return err == nil, err
		}
	}
	return false, nil
}

// Publish binds the placement descriptor to the process under the runner lock.
// The command must not start if either publication fails.
func Publish(dir process.Dir, group, lock *os.File, req *process.RequestRecord) error {
	id := filepath.Base(string(dir))
	o, err := identify(group, id)
	if err != nil {
		return err
	}
	var stat unix.Stat_t
	if err := unix.Fstat(int(lock.Fd()), &stat); err != nil {
		return err
	}
	o.LockDevice, o.LockInode = stat.Dev, stat.Ino
	keep, grace := req.KeepsLeftovers(), int64(req.Grace()/time.Second)
	o.Keep, o.Grace = &keep, &grace
	path, marker := paths(dir, id)
	root := filepath.Dir(path)
	if err := os.Mkdir(root, state.DirMode); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	// Another runner may have created the directory without yet syncing it.
	if err := syncDir(filepath.Dir(root)); err != nil {
		return err
	}
	if err := o.write(path); err != nil {
		return err
	}
	f, err := os.OpenFile(marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, state.FileMode)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return syncDir(string(dir))
}

func syncDir(path string) error {
	d, err := os.Open(path)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func (o owner) write(path string) error {
	data, err := json.Marshal(o)
	if err != nil {
		return err
	}
	root := filepath.Dir(path)
	tmp, err := os.CreateTemp(root, ".owner-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(append(data, '\n')); err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	// Only the serialized handoff can replace an existing record.
	flags := uint(unix.RENAME_NOREPLACE)
	if o.State == released || o.Deadline != 0 || o.Force {
		flags = 0
	}
	if err := unix.Renameat2(unix.AT_FDCWD, tmp.Name(), unix.AT_FDCWD, path, flags); err != nil {
		return err
	}
	return syncDir(root)
}

func readOwner(path, id string) (owner, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return owner{}, err
	}
	if !info.Mode().IsRegular() {
		return owner{}, fmt.Errorf("expected regular cgroup record %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return owner{}, err
	}
	// Duplicate fields could falsely permit withdrawal of a managed group.
	var o owner
	if json.Unmarshal(data, &o) != nil || !o.valid(id) || o.Deadline < 0 || o.State == released && (o.Force || o.Deadline != 0) {
		return owner{}, fmt.Errorf("invalid cgroup ownership record %s", path)
	}
	return o, nil
}

// CheckLock verifies the descriptor held during settlement. A live runner
// can still hold the old inode after its name was replaced.
func CheckLock(dir process.Dir, lock *os.File) error {
	id := filepath.Base(string(dir))
	path, _ := paths(dir, id)
	o, err := readOwner(path, id)
	if err != nil {
		return err
	}
	return o.checkLock(lock)
}

func (o owner) checkLock(lock *os.File) error {
	if lock != nil {
		var stat unix.Stat_t
		if err := unix.Fstat(int(lock.Fd()), &stat); err != nil {
			return err
		}
		if stat.Dev == o.LockDevice && stat.Ino == o.LockInode {
			return nil
		}
	}
	return errors.New("missing or replaced cgroup runner lock")
}

// Reconcile permits history removal only after cleanup or durable release.
// Only the coordinator sets recoverWork and uses the returned delay to
// schedule another observation. A nil lock means history is absent.
func Reconcile(dir process.Dir, lock *os.File, recoverWork bool) (time.Duration, error) {
	id := filepath.Base(string(dir))
	if !process.ValidID(id) {
		return 0, errors.New("invalid cgroup process ID")
	}
	path, marker := paths(dir, id)
	o, err := readOwner(path, id)
	if err != nil {
		return 0, err
	}
	current, err := boot.ID()
	if err != nil {
		return 0, err
	}
	if !kernelID.MatchString(current) {
		return 0, errors.New("invalid kernel boot ID")
	}
	if current != o.Boot {
		return 0, retire(dir, path, marker)
	}
	if lock != nil {
		if err := o.checkLock(lock); err != nil {
			return 0, err
		}
	}
	var delay time.Duration
	status, err := o.collect(func(group *os.File) error {
		if o.State == released {
			return nil
		}
		// An empty group can outlive withdrawn history after a failed
		// removal. Without the original lock never act on live members.
		if lock == nil {
			return errors.New("populated managed cgroup without runner lock")
		}
		var actionErr error
		delay, actionErr = o.act(dir, path, group, recoverWork)
		return actionErr
	})
	if status == removed {
		return 0, retire(dir, path, marker)
	}
	// A previous rename could have succeeded but failed to sync.
	if o.State == released {
		return 0, syncDir(filepath.Dir(path))
	}
	return delay, err
}

func retire(dir process.Dir, path, marker string) error {
	if err := os.Remove(marker); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// A previous removal may have failed at the sync, so retry that too.
	if err := syncDir(string(dir)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	return syncDir(filepath.Dir(path))
}
