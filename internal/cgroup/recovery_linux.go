package cgroup

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/bhilton/remote-agent/internal/process"
	"golang.org/x/sys/unix"
)

func (o *owner) act(dir process.Dir, path string, group *os.File, recoverWork bool) (time.Duration, error) {
	if o.Keep == nil || o.Grace == nil || *o.Grace < 0 || *o.Grace > process.MaxGraceSeconds {
		return 0, errors.New("missing or invalid cgroup policy")
	}
	grace := time.Duration(*o.Grace) * time.Second
	release, killed, err := dir.Recovery(*o.Keep, grace)
	if err != nil {
		return 0, err
	}
	if release {
		if o.Force || o.Deadline != 0 {
			return 0, errors.New("exit contradicts cgroup recovery")
		}
		next := *o
		next.State = released
		if err := next.write(path); err != nil {
			return 0, err
		}
		*o = next
		return 0, nil
	}
	if !recoverWork {
		return 0, errors.New("managed cgroup still populated")
	}
	return o.stop(path, group, grace, killed)
}

func monotonic() (int64, error) {
	var ts unix.Timespec
	err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts)
	return ts.Nano(), err
}

func (o owner) stop(path string, group *os.File, grace time.Duration, killed bool) (time.Duration, error) {
	if !o.Force && !killed && grace > 0 {
		if o.Deadline == 0 {
			// Allow a full grace after the attempt, even on partial delivery.
			signalErr := Terminate(group, filepath.Join(o.Parent, "command-"+o.ID))
			now, err := monotonic()
			if err != nil {
				return 0, err
			}
			o.Deadline = now + int64(grace)
			return min(grace, time.Second), errors.Join(signalErr, o.write(path))
		}
		now, err := monotonic()
		if err != nil {
			return 0, err
		}
		if remaining := time.Duration(o.Deadline - now); remaining > grace {
			return 0, errors.New("invalid cgroup recovery deadline")
		} else if remaining > 0 {
			return min(remaining, time.Second), nil
		}
	}
	retry := o.Force
	if !o.Force {
		o.Force = true
		if err := o.write(path); err != nil {
			return 0, err
		}
	} else if err := syncDir(filepath.Dir(path)); err != nil {
		// A previous rename may have succeeded without syncing the directory.
		return 0, err
	}
	if err := Kill(group); err != nil {
		return 0, err
	}
	// The write does not prove drain. Observe again under a fresh lock.
	if retry {
		return 0, errors.New("command cgroup remains populated after force")
	}
	return time.Second, nil
}
