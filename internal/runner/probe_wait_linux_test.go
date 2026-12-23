package runner

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestProbeWaitsForPopulationAccounting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		reads := 0
		err := waitProbeEmpty(t.Context(), func() (bool, error) {
			reads++
			return reads <= 3, nil
		})
		if err != nil || reads != 4 || time.Since(start) != 3*time.Millisecond {
			t.Fatalf("drain after %d reads in %v: %v", reads, time.Since(start), err)
		}
	})
}

func TestProbeEmptyImmediate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, want := range []error{nil, errors.New("unreadable events")} {
			start := time.Now()
			reads := 0
			err := waitProbeEmpty(t.Context(), func() (bool, error) {
				reads++
				return want != nil, want
			})
			if !errors.Is(err, want) || reads != 1 || time.Since(start) != 0 {
				t.Fatalf("want %v immediately, got %v after %d reads in %v", want, err, reads, time.Since(start))
			}
		}
	})
}

func TestProbeUsesRemainingDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 2500*time.Microsecond)
		defer cancel()
		start := time.Now()
		reads := 0
		err := waitProbeEmpty(ctx, func() (bool, error) {
			reads++
			return true, nil
		})
		if !errors.Is(err, context.DeadlineExceeded) || reads != 3 || time.Since(start) != 2500*time.Microsecond {
			t.Fatalf("timeout after %d reads in %v: %v", reads, time.Since(start), err)
		}
	})
}

func TestProbeCanceled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		reads := 0
		empty := func() (bool, error) {
			reads++
			cancel()
			return false, nil
		}
		for range 2 {
			if err := waitProbeEmpty(ctx, empty); !errors.Is(err, context.Canceled) || reads != 1 {
				t.Fatalf("canceled during or before read: %v after %d reads", err, reads)
			}
		}
	})
}
