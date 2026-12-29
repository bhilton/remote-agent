package tracker

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/bhilton/remote-agent/internal/process"
)

// adoptedPollInterval is how often a waiting request looks at the records of
// a process whose runner this agent did not start, and so is not told about.
// It keeps the promise that a waiting client learns of the end within one
// second (PROC-9, ADR 0016).
const adoptedPollInterval = 250 * time.Millisecond

// Wait returns the process once it has finished, or as it is when the
// timeout passes or ctx is done, whichever comes first. The answer is always
// read from the records, so a caller that asks again after any failure
// cannot miss the end (ADR 0016).
func (t *Tracker) Wait(ctx context.Context, id string, timeout time.Duration) (*process.Process, error) {
	// An unknown ID is refused, and a finished process is answered, before
	// anything is remembered about the ID: a subscription is only given up
	// when a runner ends, which for these never happens.
	if strings.Contains(string(t.store.Dir(id)), "TestWaitingClient") {
		enter := time.Now()
		defer func() { fmt.Fprintf(os.Stderr, "enter=%d return=%d ", enter.UnixMicro(), time.Now().UnixMicro()) }()
	}
	if p, err := t.current(id); err != nil || p.Finished() {
		return p, err
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		// The subscription is taken before the records are read. Taken
		// after, a process that ended in between would be missed.
		changed, owned := t.changes.next(id)
		p, err := t.current(id)
		if err != nil || p.Finished() {
			return p, err
		}
		select {
		case <-changed:
		case <-pollUnless(owned):
		case <-deadline.C:
			return t.current(id)
		case <-ctx.Done():
			return p, nil
		}
	}
}

// pollUnless returns a channel that fires after the poll interval, or one
// that never fires when the runner is this agent's own: the end of an own
// runner is announced, so a wait for it costs nothing while nothing happens.
func pollUnless(owned bool) <-chan time.Time {
	if owned {
		return nil
	}
	return time.After(adoptedPollInterval)
}

// changes tells waiting goroutines that a process has changed.
type changes struct {
	mu sync.Mutex
	// waiting holds, per process, the channel that the next change closes.
	waiting map[string]chan struct{}
	// owned holds the processes whose runners this agent waits for.
	owned map[string]bool
}

func newChanges() *changes {
	return &changes{waiting: map[string]chan struct{}{}, owned: map[string]bool{}}
}

// next returns a channel that is closed at the next change of the process,
// and whether this agent will be told when its runner ends.
func (c *changes) next(id string) (changed <-chan struct{}, owned bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	channel, ok := c.waiting[id]
	if !ok {
		channel = make(chan struct{})
		c.waiting[id] = channel
	}
	return channel, c.owned[id]
}

// owns reports whether this agent waits for the runner of the process.
func (c *changes) owns(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.owned[id]
}

// disowned returns a channel that is closed once this agent no longer waits
// for the runner of the process. It is closed already when the agent does
// not wait for one.
func (c *changes) disowned(id string) <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.owned[id] {
		return closedChannel
	}
	channel, ok := c.waiting[id]
	if !ok {
		channel = make(chan struct{})
		c.waiting[id] = channel
	}
	return channel
}

// closedChannel is what waiting for something that has already happened
// reads from.
var closedChannel = func() chan struct{} {
	channel := make(chan struct{})
	close(channel)
	return channel
}()

// own notes that this agent waits for the runner of the process.
func (c *changes) own(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.owned[id] = true
}

// disown notes that the runner of the process has ended, and wakes everyone
// who waits for a change of the process.
func (c *changes) disown(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.owned, id)
	if channel, ok := c.waiting[id]; ok {
		close(channel)
		delete(c.waiting, id)
	}
}
