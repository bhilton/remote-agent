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
func Publish(dir process.Dir, group *os.File) error {
	id := filepath.Base(string(dir))
	o, err := identify(group, id)
	if err != nil {
		return err
	}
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
	if o.State == released {
		flags = 0
	}
	if err := unix.Renameat2(unix.AT_FDCWD, tmp.Name(), unix.AT_FDCWD, path, flags); err != nil {
		return err
	}
	return syncDir(root)
}

// Reconcile permits history removal only after cleanup or durable release.
// The agent serializes calls and holds the runner lock while history exists.
// Only a confirmed ordinary exit with keep authorizes release.
func Reconcile(dir process.Dir, locked bool) error {
	id := filepath.Base(string(dir))
	if !process.ValidID(id) {
		return errors.New("invalid cgroup process ID")
	}
	path, marker := paths(dir, id)
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("expected regular cgroup record %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	// Reject duplicate fields. A second state or boot ID could falsely
	// permit withdrawal of a managed group.
	var o owner
	if json.Unmarshal(data, &o) != nil || !o.valid(id) {
		return fmt.Errorf("invalid cgroup ownership record %s", path)
	}
	current, err := boot.ID()
	if err != nil {
		return err
	}
	if !kernelID.MatchString(current) {
		return errors.New("invalid kernel boot ID")
	}
	if current != o.Boot {
		return retire(dir, path, marker)
	}
	status, err := o.collect()
	if status == removed {
		return retire(dir, path, marker)
	}
	// A previous rename could have succeeded but failed to sync.
	// Once released, even loss of delegation cannot undo release.
	if o.State == released {
		return syncDir(filepath.Dir(path))
	}
	if err != nil {
		return err
	}
	if status == empty {
		// Leave the record for another attempt at housekeeping.
		return nil
	}
	if !locked || !dir.ReleasedChildren() {
		return errors.New("managed cgroup still populated")
	}
	o.State = released
	return o.write(path)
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
