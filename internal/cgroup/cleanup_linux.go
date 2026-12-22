package cgroup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/bhilton/remote-agent/internal/process"
	"github.com/bhilton/remote-agent/internal/state"
	"golang.org/x/sys/unix"
)

// Disposition describes cleanup independently of the command outcome.
type Disposition string

const (
	// Unconfirmed means no terminal disposition has been established.
	Unconfirmed Disposition = "unconfirmed"
	// Confirmed means managed work has drained.
	Confirmed Disposition = "confirmed"
	// Released means kept children were intentionally released.
	Released Disposition = "released"
)

// Result separates cleanup from the coordinator's next observation.
type Result struct {
	Disposition Disposition
	Delay       time.Duration
}

func markerPath(dir process.Dir, d Disposition) string {
	if d == Unconfirmed {
		return filepath.Join(string(dir), "cgroup.pending")
	}
	return filepath.Join(string(dir), "cgroup."+string(d))
}

func readAllMarkers(dir process.Dir) (Disposition, error) {
	return readMarkers(dir, Unconfirmed, Confirmed, Released)
}

func readMarkers(dir process.Dir, candidates ...Disposition) (Disposition, error) {
	var marker Disposition
	for _, d := range candidates {
		name := markerPath(dir, d)
		info, err := os.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if marker != "" || !info.Mode().IsRegular() || info.Size() != 0 {
			return "", fmt.Errorf("invalid or conflicting cgroup marker %s", name)
		}
		marker = d
	}
	return marker, nil
}

func (o owner) terminal() Disposition {
	if o.State == released {
		return Released
	}
	return Confirmed
}

// Report reads retained evidence without taking a runner lock or acting on work.
func Report(dir process.Dir) Disposition {
	id := filepath.Base(string(dir))
	if !process.ValidID(id) {
		return Unconfirmed
	}
	// Look for pending and independent evidence before terminal markers.
	// A concurrent rename and owner retirement must never hide ownership.
	if _, err := os.Lstat(markerPath(dir, Unconfirmed)); !errors.Is(err, os.ErrNotExist) {
		return Unconfirmed
	}
	o, ownerErr := readOwner(ownerPath(dir, id), id)
	marker, err := readMarkers(dir, Confirmed, Released)
	if err != nil {
		return Unconfirmed
	}
	if errors.Is(ownerErr, os.ErrNotExist) {
		return marker
	}
	if ownerErr != nil || marker != o.terminal() {
		return Unconfirmed
	}
	// A confirmed marker may coexist with a managed owner during
	// retirement. A populated group would contradict that marker.
	if marker == Confirmed {
		same, err := o.sameBoot()
		if err != nil {
			return Unconfirmed
		}
		if same {
			if status, err := o.inspect(nil); err != nil || status == populated {
				return Unconfirmed
			}
		}
	}
	return marker
}

func commitMarker(dir process.Dir, previous, target Disposition) error {
	pending := markerPath(dir, Unconfirmed)
	if previous == "" {
		// Publication can stop between writing the owner and creating pending.
		if err := createPending(pending); err != nil {
			return err
		}
	}
	if previous != target {
		if err := unix.Renameat2(unix.AT_FDCWD, pending, unix.AT_FDCWD, markerPath(dir, target), unix.RENAME_NOREPLACE); err != nil {
			return err
		}
	}
	// A prior attempt may have renamed successfully but failed here.
	return syncDir(string(dir))
}

func createPending(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, state.FileMode)
	if err != nil {
		return err
	}
	return f.Close()
}
