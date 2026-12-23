package cgroup

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/bhilton/remote-agent/internal/process"
	"golang.org/x/sys/unix"
)

// Activity distinguishes healthy concurrency from an idle release boundary.
// Outstanding owners must be checked again even when their groups are empty.
type Activity struct {
	Busy        bool
	Outstanding bool
}

// Assessment shares one retry deadline across candidates while the tracker
// holds its locks. Start each scan with the zero value.
type Assessment struct {
	deadline time.Time
}

// Assess observes a candidate without settling it or changing its group.
// Callers exclude agent-held runner locks and ownership transitions.
func (a *Assessment) Assess(dir process.Dir) (Activity, error) {
	id := filepath.Base(string(dir))
	path := ownerPath(dir, id)
	o, err := readOwner(path, id)
	if errors.Is(err, os.ErrNotExist) {
		// Read completion before the marker. An unfinished launch remains a
		// candidate even if neither publication is visible yet.
		finished, finishErr := dir.Finished()
		marker, errMarker := readAllMarkers(dir)
		if errMarker != nil {
			return Activity{}, errMarker
		}
		if marker != Unconfirmed {
			return withoutOwner(dir, finished && finishErr == nil)
		}
		// Publication can race the first lookup. Pending alone is unsafe.
		o, err = readOwner(path, id)
	}
	if err != nil {
		return Activity{}, err
	}
	// Keep the original owner but refresh lock and completion evidence
	// along with group identity if the runner exits during removal.
	return a.check(func() (Activity, error) { return o.assess(dir) })
}

func (a *Assessment) check(inspect func() (Activity, error)) (Activity, error) {
	for attempt := 0; ; attempt++ {
		activity, err := inspect()
		e, ok := errors.AsType[eventsError](err)
		if !ok || !(errors.Is(e, unix.ENOENT) || errors.Is(e, unix.ENODEV)) {
			return activity, err
		}
		// A racing rmdir often completes before an immediate second look.
		if attempt == 0 {
			continue
		}
		if a.deadline.IsZero() {
			a.deadline = time.Now().Add(10 * time.Millisecond)
		}
		if time.Until(a.deadline) < time.Millisecond {
			return activity, err
		}
		time.Sleep(time.Millisecond)
	}
}

func withoutOwner(dir process.Dir, finished bool) (Activity, error) {
	if !finished {
		// Never compete for a lock before a runner has published its owner.
		_, err := os.Lstat(string(dir))
		return Activity{Busy: !errors.Is(err, os.ErrNotExist)}, nil
	}
	lock, busy, err := dir.ProbeRunnerLock()
	if lock != nil {
		lock.Close()
	}
	return Activity{Busy: busy || err != nil && !errors.Is(err, os.ErrNotExist)}, nil
}

func (o owner) assess(dir process.Dir) (Activity, error) {
	same, err := o.sameBoot()
	activity := Activity{Outstanding: true}
	if err != nil || !same {
		return activity, err
	}
	lock, busy, lockErr := dir.ProbeRunnerLock()
	if lock != nil {
		defer lock.Close()
		// An empty group permits new work, but a free replacement cannot
		// prove the original runner is gone before it places the command.
		lockErr = o.checkLock(lock)
	}
	absent := false
	if lock == nil {
		_, statErr := os.Lstat(string(dir))
		absent = errors.Is(statErr, os.ErrNotExist)
	}
	activity.Busy = busy || lockErr != nil && !absent
	var marker Disposition
	var markerErr error
	if o.State == released {
		// A release rename alone may precede a failed sync. The marker is
		// published only after sync and only then can history be withdrawn.
		marker, markerErr = readAllMarkers(dir)
		if markerErr == nil && (marker == Released || absent) {
			return activity, nil
		}
	}
	// Observe completion after the lock probe and before population. A
	// healthy runner can drain and finish between any two observations.
	finished, finishErr := dir.Finished()
	status, err := o.inspect(nil)
	if err != nil || status != populated {
		return activity, err
	}
	// Placement follows marker publication. Checking after population
	// avoids mistaking a launch in progress for a missing marker.
	if o.State == managed {
		marker, markerErr = readAllMarkers(dir)
	}
	if markerErr != nil {
		return activity, markerErr
	}
	if o.State != managed || marker != Unconfirmed || o.Force || o.Deadline != 0 {
		return activity, errors.New("populated cgroup without a coherent managed owner or durable release")
	}
	if lockErr != nil {
		return activity, lockErr
	}
	if !busy {
		return activity, errors.New("populated managed cgroup has no runner")
	}
	if finished {
		return activity, errors.New("finished process has a populated managed cgroup")
	}
	return activity, finishErr
}
