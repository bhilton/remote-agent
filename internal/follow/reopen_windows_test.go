package follow

import (
	"github.com/bhilton/remote-agent/internal/files"
	"golang.org/x/sys/windows"
	"os"
	"testing"
)

// Hold a read lock over the saved prefix to distinguish open from verification.
func TestResumeTrailObservation(t *testing.T) {
	d := newLogDir(t)
	d.write("a", "first")
	live := d.follower("", "a")
	d.pass(live)
	saved := live.Cursor()
	d.append("a", "tail")
	h, err := os.OpenFile(d.path("a"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	var offset windows.Overlapped
	if err := windows.LockFileEx(windows.Handle(h.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 5, 0, &offset); err != nil {
		t.Fatal(err)
	}
	fresh, err := files.Open(d.path("a"))
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	verify := newDelivery(fresh, 5).takeTrail()
	t.Logf("lock: opened=true verification=%v", verify)
	resumed := d.follower(saved, "a")
	show := func(label string, f *Follower) {
		events := d.pass(f)
		positions, err := decodeCursor(f.Cursor())
		if err != nil {
			t.Fatal(err)
		}
		var offsets []int64
		for _, p := range positions {
			offsets = append(offsets, p.Offset)
		}
		t.Logf("control: %s events=%v offsets=%v", label, events, offsets)
	}
	show("live", live)
	show("reconnect", resumed)
	if err := windows.UnlockFileEx(windows.Handle(h.Fd()), 0, 5, 0, &offset); err != nil {
		t.Fatal(err)
	}
	show("live-recovery", live)
	show("reconnect-recovery", resumed)
}
