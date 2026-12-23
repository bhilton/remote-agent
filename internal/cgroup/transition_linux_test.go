package cgroup

import (
	"errors"
	"os"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bhilton/remote-agent/internal/process"
	"golang.org/x/sys/unix"
)

func TestAdmissionVerifiesRemovalAfterEventsDisappear(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var a Assessment
		start := time.Now()
		reads := 0
		activity, err := a.check(func() (Activity, error) {
			reads++
			switch reads {
			case 1:
				return Activity{}, eventsError{unix.ENODEV}
			case 2:
				return Activity{}, eventsError{unix.ENOENT}
			default:
				return Activity{Outstanding: true}, nil
			}
		})
		if err != nil || !activity.Outstanding || reads != 3 || time.Since(start) != time.Millisecond {
			t.Fatalf("activity %v after %d reads in %v: %v", activity, reads, time.Since(start), err)
		}
	})
}

func TestAssessmentSharesDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var a Assessment
		reads := 0
		start := time.Now()
		_, err := a.check(func() (Activity, error) {
			reads++
			if reads == 1 {
				return Activity{}, eventsError{unix.ENOENT}
			}
			return Activity{}, nil
		})
		if err != nil || reads != 2 || time.Since(start) != 0 {
			t.Fatalf("immediate retry after %d reads in %v: %v", reads, time.Since(start), err)
		}

		// Time spent on other candidates before the first delay is free.
		time.Sleep(time.Second)
		start = time.Now()
		_, err = a.check(func() (Activity, error) {
			if time.Since(start) < 4*time.Millisecond {
				return Activity{}, eventsError{unix.ENODEV}
			}
			return Activity{}, nil
		})
		if err != nil || time.Since(start) != 4*time.Millisecond {
			t.Fatalf("first delay took %v: %v", time.Since(start), err)
		}

		reads = 0
		_, err = a.check(func() (Activity, error) {
			reads++
			return Activity{}, eventsError{unix.ENOENT}
		})
		if !errors.Is(err, unix.ENOENT) || reads != 8 || time.Since(start) != 10*time.Millisecond {
			t.Fatalf("second owner took %d reads, total %v: %v", reads, time.Since(start), err)
		}
	})
}

func TestAssessmentOnlyRetriesDisappearingEvents(t *testing.T) {
	group, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer group.Close()
	_, missing := observe(group)
	if !errors.Is(missing, unix.ENOENT) {
		t.Fatalf("missing events: %v", missing)
	}
	_, parent := openAt(group, "missing", unix.O_DIRECTORY)
	if !errors.Is(parent, unix.ENOENT) {
		t.Fatalf("missing parent: %v", parent)
	}
	for _, want := range []error{parent, unix.ENODEV, eventsError{unix.EACCES}, eventsError{unix.EIO}} {
		reads := 0
		_, err := new(Assessment).check(func() (Activity, error) {
			reads++
			return Activity{}, want
		})
		if err != want || reads != 1 {
			t.Fatalf("want %v immediately, got %v after %d reads", want, err, reads)
		}
	}
	reads := 0
	_, err = new(Assessment).check(func() (Activity, error) {
		reads++
		if reads == 1 {
			return Activity{}, missing
		}
		return Activity{}, parent
	})
	if err != parent || reads != 2 {
		t.Fatalf("missing events followed by missing parent: %v after %d reads", err, reads)
	}
}

// Inject only the disappearing file. Use the delegated fixture to observe
// the actual replacement group or populated group without a runner.
func checkAfterEventsLoss(t *testing.T, dir process.Dir) {
	t.Helper()
	o, err := readOwner(ownerPath(dir, testID), testID)
	if err != nil {
		t.Fatal(err)
	}
	reads := 0
	activity, err := new(Assessment).check(func() (Activity, error) {
		reads++
		if reads <= 2 {
			return Activity{Busy: true}, eventsError{unix.ENODEV}
		}
		return o.assess(dir)
	})
	if err == nil || errors.Is(err, unix.ENODEV) || reads != 3 || !activity.Outstanding {
		t.Fatalf("expected admission refusal after events loss, got %+v after %d reads: %v", activity, reads, err)
	}
}
