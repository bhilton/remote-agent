package acceptance

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bhilton/remote-agent/client"
)

// followed is an open follow request and everything it has delivered, in
// the form a case states its expectations in.
type followed struct {
	t      *testing.T
	stream *client.FollowStream
	cancel context.CancelFunc

	// events holds one line per event other than data: the event, the
	// number of the file, and the name or the offset where the event
	// carries one, such as "found 1 app.log 0" or "rotated 1 4".
	events []string
	// data holds what was delivered for each file number in this request.
	data map[int]string
	// next is the offset that the next data of each file must have.
	next map[int]int64
	// cursor is the cursor of the last batch.
	cursor string
}

// follow opens a follow request. The request is given up when the case
// ends, or after processTimeout, so that a case that waits for something
// that never comes fails instead of hanging.
func follow(t *testing.T, agent *Agent, opts client.FollowOptions) *followed {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), processTimeout)
	stream, err := agent.Client.Follow(ctx, opts)
	if err != nil {
		cancel()
		t.Fatalf("following %q: %v", opts.Paths, err)
	}
	f := &followed{t: t, stream: stream, cancel: cancel, data: map[int]string{}, next: map[int]int64{}, cursor: opts.Cursor}
	t.Cleanup(f.close)
	return f
}

// close ends the request, as a lost connection does.
func (f *followed) close() {
	f.cancel()
	_ = f.stream.Close()
}

// read takes the next batch. It returns the error that ended the stream.
func (f *followed) read() error {
	f.t.Helper()
	batch, err := f.stream.Next()
	if err != nil {
		return err
	}
	if batch.Cursor == "" {
		f.t.Fatalf("a batch with the events %+v has no cursor", batch.Events)
	}
	f.cursor = batch.Cursor
	for _, event := range batch.Events {
		f.take(event)
	}
	return nil
}

// take records one event, and checks that data arrives in order and
// without a gap.
func (f *followed) take(event client.FollowEvent) {
	f.t.Helper()
	name := filepath.Base(event.Path)
	switch event.Event {
	case client.FollowData:
		if event.Offset != f.next[event.File] || len(event.Data) == 0 {
			f.t.Fatalf("file %d: %d bytes of data for offset %d, want data for offset %d", event.File, len(event.Data), event.Offset, f.next[event.File])
		}
		f.data[event.File] += string(event.Data)
		f.next[event.File] += int64(len(event.Data))
	case client.FollowFound:
		f.next[event.File] = event.Offset
		f.events = append(f.events, fmt.Sprintf("found %d %s %d", event.File, name, event.Offset))
	case client.FollowTruncated:
		f.next[event.File] = 0
		f.events = append(f.events, fmt.Sprintf("truncated %d", event.File))
	case client.FollowRenamed:
		f.events = append(f.events, fmt.Sprintf("renamed %d %s", event.File, name))
	case client.FollowRotated, client.FollowRemoved:
		f.events = append(f.events, fmt.Sprintf("%s %d %d", event.Event, event.File, event.Offset))
	case client.FollowLost:
		f.events = append(f.events, fmt.Sprintf("lost %s %d", name, event.Offset))
	default:
		f.events = append(f.events, fmt.Sprintf("%s %d %s %q", event.Event, event.File, name, event.Message))
	}
}

// until reads batches until done reports true.
func (f *followed) until(what string, done func() bool) {
	f.t.Helper()
	for !done() {
		if err := f.read(); err != nil {
			f.t.Fatalf("waiting for %s: the stream ended with %v; so far the events %q and the data %v", what, err, f.events, f.data)
		}
	}
}

// untilEvents reads until every one of the events has arrived.
func (f *followed) untilEvents(events ...string) {
	f.t.Helper()
	f.until(fmt.Sprintf("the events %q", events), func() bool {
		for _, event := range events {
			if !slices.Contains(f.events, event) {
				return false
			}
		}
		return true
	})
}

// untilData reads until the file has delivered exactly the content. More
// than the content fails the case.
func (f *followed) untilData(file int, content string) {
	f.t.Helper()
	f.until(fmt.Sprintf("file %d to deliver %q", file, content), func() bool {
		if len(f.data[file]) > len(content) {
			f.t.Fatalf("file %d delivered %q, want %q", file, f.data[file], content)
		}
		return f.data[file] == content
	})
}

// requireEvents fails the case unless exactly these events arrived, in this
// order.
func (f *followed) requireEvents(events ...string) {
	f.t.Helper()
	if !slices.Equal(f.events, events) {
		f.t.Errorf("the events are\n     %q\nwant %q", f.events, events)
	}
}
