package acceptance

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"sync"
	"testing"
	"time"
)

// Zero means omitted. Some operations have different defaults for each
// phase but share one deadline when the caller supplies an allowance.
type allowance time.Duration

var (
	startup      = limitFlag("startup")
	shutdown     = limitFlag("shutdown")
	requestLimit = limitFlag("request")
	processLimit = limitFlag("process")
	helperLimit  = limitFlag("helper")
)

func limitFlag(name string) *allowance {
	var a allowance
	flag.Func(name+"-timeout", "maximum "+name+" duration (positive, at most 24h)", a.set)
	return &a
}

func (a *allowance) set(s string) error {
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 || d > 24*time.Hour {
		return fmt.Errorf("invalid duration %q, want (0, 24h]", s)
	}
	*a = allowance(d)
	return nil
}

func (a allowance) or(fallback time.Duration) time.Duration {
	if a != 0 {
		return time.Duration(a)
	}
	return fallback
}

// Calculate the reserve once. Recalculating it on each restart would
// gradually consume the time set aside for cleanup.
var cases sync.Map // *testing.T -> context.Context

func caseContext(t *testing.T) context.Context {
	end, ok := t.Deadline()
	if !ok {
		return t.Context()
	}
	if c, ok := cases.Load(t); ok {
		return c.(context.Context)
	}
	ctx, cancel := context.WithDeadline(t.Context(), caseDeadline(time.Now(), end))
	if c, loaded := cases.LoadOrStore(t, ctx); loaded {
		cancel()
		return c.(context.Context)
	}
	t.Cleanup(func() { cancel(); cases.Delete(t) })
	return ctx
}

func caseDeadline(start, end time.Time) time.Time {
	return end.Add(-min(10*time.Second, max(0, end.Sub(start)/10)))
}

// Cleanup must still work when the observation context has expired.
func cleanupContext(t *testing.T) (context.Context, context.CancelFunc) {
	if end, ok := t.Deadline(); ok {
		return context.WithDeadline(context.Background(), end)
	}
	return context.WithCancel(context.Background())
}

type observation struct {
	ctx                    context.Context
	cancel                 context.CancelFunc
	start                  time.Time
	limit, original, pause time.Duration
	attempts               int
	longPoll               bool
}

func observe(parent context.Context, start time.Time, limit allowance, original time.Duration) *observation {
	w := &observation{start: start, limit: limit.or(original), original: original, pause: pollInterval}
	w.ctx, w.cancel = context.WithDeadline(parent, start.Add(w.limit))
	return w
}

func observeOnce(parent context.Context, limit allowance, original time.Duration) *observation {
	w := observe(parent, time.Now(), limit, original)
	w.attempts = 1
	return w
}

func (w *observation) String() string {
	parent := ""
	if end, ok := w.ctx.Deadline(); ok && end.Before(w.start.Add(w.limit)) {
		parent = fmt.Sprintf(", limited by parent to %s", end.Sub(w.start))
	}
	return fmt.Sprintf("allowance %s%s, elapsed %s, attempts %d", w.limit, parent, time.Since(w.start), w.attempts)
}

func (w *observation) expired() bool {
	end, _ := w.ctx.Deadline()
	return w.ctx.Err() != nil || !time.Now().Before(end)
}

// next only paces retries. The caller decides what warrants another look.
func (w *observation) next() bool {
	if w.attempts > 0 && !w.longPoll && !w.expired() {
		if time.Since(w.start) >= w.original {
			w.pause = min(time.Second, 2*w.pause)
		}
		select {
		case <-time.After(w.pause):
		case <-w.ctx.Done():
			return false
		}
	}
	if w.expired() {
		return false
	}
	w.attempts++
	return true
}

func interrupted(err error) bool {
	var n net.Error
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.As(err, &n) && n.Timeout()
}
