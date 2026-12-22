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

func ownerPath(dir process.Dir, id string) string {
	return filepath.Join(dir.CgroupsDir(), id+".json")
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
	if _, err := os.Lstat(ownerPath(dir, id)); !errors.Is(err, os.ErrNotExist) {
		return err == nil, err
	}
	marker, err := readMarkers(dir, Unconfirmed, Confirmed, Released)
	return marker == Unconfirmed, err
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
	path := ownerPath(dir, id)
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
	if err := createPending(markerPath(dir, Unconfirmed)); err != nil {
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
	// Older records can omit the policy. An explicit stop policy rules
	// out release even if a matching release marker is present.
	if o.State == released && o.Keep != nil && !*o.Keep {
		return owner{}, fmt.Errorf("cgroup release contradicts retention policy in %s", path)
	}
	return o, nil
}

// CheckLock verifies the descriptor held during settlement. A live runner
// can still hold the old inode after its name was replaced.
func CheckLock(dir process.Dir, lock *os.File) error {
	id := filepath.Base(string(dir))
	path := ownerPath(dir, id)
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
func Reconcile(dir process.Dir, lock *os.File, recoverWork bool) (Result, error) {
	unresolved := Result{Disposition: Unconfirmed}
	id := filepath.Base(string(dir))
	if !process.ValidID(id) {
		return unresolved, errors.New("invalid cgroup process ID")
	}
	marker, err := readMarkers(dir, Unconfirmed, Confirmed, Released)
	if err != nil {
		return unresolved, err
	}
	path := ownerPath(dir, id)
	o, err := readOwner(path, id)
	if err != nil {
		return unresolved, err
	}
	if marker != "" && marker != Unconfirmed && marker != o.terminal() {
		return unresolved, errors.New("cgroup marker conflicts with ownership")
	}
	if o.State == released {
		// Retry the independent commit before publishing release in history.
		if err := syncDir(filepath.Dir(path)); err != nil {
			return unresolved, err
		}
	}
	same, err := o.sameBoot()
	if err != nil {
		return unresolved, err
	}
	status := removed
	if same {
		if lock != nil {
			if err := o.checkLock(lock); err != nil {
				return unresolved, err
			}
		}
		status, err = o.inspect(func(group *os.File) error {
			if o.State == released {
				return nil
			}
			if lock == nil || marker == Confirmed {
				return errors.New("unexpected populated managed cgroup")
			}
			var actionErr error
			unresolved.Delay, actionErr = o.act(dir, path, group, recoverWork)
			return actionErr
		})
		if o.State != released && (err != nil || status == populated) {
			return unresolved, err
		}
	}
	// Empty groups can await housekeeping independently of history.
	if _, err := os.Lstat(string(dir)); err == nil {
		if err := commitMarker(dir, marker, o.terminal()); err != nil {
			return unresolved, err
		}
	} else if lock != nil || !errors.Is(err, os.ErrNotExist) {
		return unresolved, err
	}
	result := Result{Disposition: o.terminal()}
	if status != removed {
		return result, nil
	}
	if err := os.Remove(path); err != nil {
		return result, err
	}
	return result, syncDir(filepath.Dir(path))
}

func (o owner) sameBoot() (bool, error) {
	current, err := boot.ID()
	if err != nil {
		return false, err
	}
	if !kernelID.MatchString(current) {
		return false, errors.New("invalid kernel boot ID")
	}
	return current == o.Boot, nil
}
