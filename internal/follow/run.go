package follow

import (
	"context"
	"time"
)

// RunOptions say how a Follower runs.
type RunOptions struct {
	// Interval is the pause between two passes while there is nothing to
	// deliver. It also spaces retries of pending positions during busy passes.
	Interval time.Duration
	// KeepAlive is the longest time without an event. When it has passed,
	// the cursor is sent again, so that a client can tell a quiet log from
	// an agent that it no longer reaches.
	KeepAlive time.Duration
	// Once ends the run as soon as everything that is there was delivered.
	Once bool
	// StartAtEnd records current ends without delivering history. Requires Once and no cursor.
	StartAtEnd bool
}

// Run runs passes until ctx is done, and returns the error of ctx then.
// With Once it returns nil as soon as a pass has nothing more to deliver;
// the last event is then a cursor. emit receives every event, and flush is
// called whenever events should reach the client. An error of either ends
// the run and is returned.
func (f *Follower) Run(ctx context.Context, opts RunOptions, emit func(Event) error, flush func() error) error {
	lastEvent := time.Now()
	sendCursor := func() error {
		lastEvent = time.Now()
		if err := emit(Event{Kind: Cursor, Cursor: f.Cursor()}); err != nil {
			return err
		}
		return flush()
	}
	// A pass would consume appends made after a file's end was recorded.
	if opts.StartAtEnd {
		if err := f.checkpoint(emit); err != nil {
			return err
		}
		return sendCursor()
	}
	var extraPass *bool
	if opts.Once {
		extraPass = new(true)
	}
	var nextRetry time.Time
	for {
		retry := len(f.pending) > 0 && !time.Now().Before(nextRetry)
		if retry {
			nextRetry = time.Now().Add(opts.Interval)
		}
		progress, more, err := f.runPass(emit, retry, extraPass)
		if err != nil {
			return err
		}
		if progress {
			lastEvent = time.Now()
			if err := flush(); err != nil {
				return err
			}
		}
		switch {
		case more:
			// Keep delivering, but not past the end of the request.
			if err := ctx.Err(); err != nil {
				return err
			}
			continue
		case opts.Once && progress:
			return nil
		case opts.Once:
			return sendCursor()
		case time.Since(lastEvent) >= opts.KeepAlive:
			if err := sendCursor(); err != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(opts.Interval):
		}
	}
}
