package follow

import (
	"bytes"
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/internal/files"
)

// kinds returns the kinds of the events that a run emitted.
type kinds struct {
	mu   sync.Mutex
	list []string
}

func (k *kinds) emit(event Event) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.list = append(k.list, event.Kind)
	return nil
}

func (k *kinds) count(kind string) int {
	k.mu.Lock()
	defer k.mu.Unlock()
	count := 0
	for _, each := range k.list {
		if each == kind {
			count++
		}
	}
	return count
}

func (k *kinds) last() string {
	k.mu.Lock()
	defer k.mu.Unlock()
	if len(k.list) == 0 {
		return ""
	}
	return k.list[len(k.list)-1]
}

func noFlush() error { return nil }

// A run that is asked to deliver once ends by itself, and always with a
// cursor, so that the client has one to go on from.
func TestRunOnce(t *testing.T) {
	d := newLogDir(t)
	events := &kinds{}
	empty := d.follower("", "app.log")
	if err := empty.Run(context.Background(), RunOptions{Once: true}, events.emit, noFlush); err != nil {
		t.Fatal(err)
	}
	if events.count(Cursor) != 1 || events.last() != Cursor {
		t.Errorf("a run with nothing to deliver emitted %v, want one cursor", events.list)
	}

	d.write("app.log", "one\n")
	events = &kinds{}
	f := d.follower("", "app.log")
	if err := f.Run(context.Background(), RunOptions{Once: true}, events.emit, noFlush); err != nil {
		t.Fatal(err)
	}
	if events.count(Data) != 1 || events.count(Cursor) != 1 || events.last() != Cursor {
		t.Errorf("a run with one file emitted %v, want its data and one cursor at the end", events.list)
	}
}

// A run goes on until its context is done, delivers what is appended in the
// meantime, and sends the cursor again while the files are quiet.
func TestRunFollowsUntilItsContextIsDone(t *testing.T) {
	d := newLogDir(t)
	d.write("app.log", "one\n")
	f := d.follower("", "app.log")
	events := &kinds{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	opts := RunOptions{Interval: 5 * time.Millisecond, KeepAlive: 20 * time.Millisecond}
	go func() { done <- f.Run(ctx, opts, events.emit, noFlush) }()

	waitFor(t, "the first data", func() bool { return events.count(Data) == 1 })
	d.append("app.log", "two\n")
	waitFor(t, "the appended data", func() bool { return events.count(Data) == 2 })
	cursors := events.count(Cursor)
	waitFor(t, "a cursor while nothing happens", func() bool { return events.count(Cursor) > cursors })

	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("the run ended with %v, want the error of its context", err)
	}
}

func waitFor(t *testing.T, what string, reached func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !reached() {
		if time.Now().After(deadline) {
			t.Fatalf("%s did not come", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// lockedBuffer is a buffer that a test reads while Tail writes to it.
type lockedBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *lockedBuffer) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(data)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}

// tail starts Tail on a file of the directory and returns what it writes
// and how it ends.
func (d *logDir) tail(ctx context.Context, name string, offset int64) (*lockedBuffer, <-chan error) {
	d.t.Helper()
	file, err := files.Open(d.path(name))
	if err != nil {
		d.t.Fatal(err)
	}
	output := &lockedBuffer{}
	done := make(chan error, 1)
	go func() {
		defer file.Close()
		done <- Tail(ctx, file, d.path(name), offset, 5*time.Millisecond, output, func() {})
	}()
	return output, done
}

func TestTailDeliversWhatIsAppended(t *testing.T) {
	d := newLogDir(t)
	d.write("app.log", "one\ntwo\n")
	ctx, cancel := context.WithCancel(context.Background())
	output, done := d.tail(ctx, "app.log", 4)
	waitFor(t, "the content from the offset on", func() bool { return output.String() == "two\n" })
	d.append("app.log", "three\n")
	waitFor(t, "the appended line", func() bool { return output.String() == "two\nthree\n" })
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("Tail ended with %v, want the error of its context", err)
	}
}

// When the name no longer stands for the file, Tail delivers what the file
// still got and then gives up: bytes of the file that has the name now do
// not continue the bytes delivered so far.
func TestTailGivesUpWhenTheFileIsNoLongerThere(t *testing.T) {
	changes := map[string]func(d *logDir){
		"renamed": func(d *logDir) {
			d.append("app.log", "last\n")
			d.rename("app.log", "app.log.1")
		},
		"replaced": func(d *logDir) {
			d.append("app.log", "last\n")
			d.rename("app.log", "app.log.1")
			d.write("app.log", "a new file that is longer than the old one\n")
		},
		"removed": func(d *logDir) {
			d.append("app.log", "last\n")
			if err := os.Remove(d.path("app.log")); err != nil {
				d.t.Fatal(err)
			}
		},
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			d := newLogDir(t)
			d.write("app.log", "one\n")
			output, done := d.tail(context.Background(), "app.log", 0)
			waitFor(t, "the content", func() bool { return output.String() == "one\n" })
			change(d)
			if err := <-done; !errors.Is(err, ErrNoLongerThere) {
				t.Errorf("Tail ended with %v, want ErrNoLongerThere", err)
			}
			if got := output.String(); got != "one\nlast\n" {
				t.Errorf("Tail delivered %q, want the file to its end and nothing of another file", got)
			}
		})
	}
}

func TestTailGivesUpWhenTheFileIsTruncated(t *testing.T) {
	d := newLogDir(t)
	d.write("app.log", "one\ntwo\n")
	output, done := d.tail(context.Background(), "app.log", 0)
	waitFor(t, "the content", func() bool { return output.String() == "one\ntwo\n" })
	d.write("app.log", "x\n")
	if err := <-done; !errors.Is(err, ErrNoLongerThere) {
		t.Errorf("Tail ended with %v, want ErrNoLongerThere", err)
	}
}

// A file that was emptied and written again past the offset is as long as
// before or longer, so its size does not show what happened. The bytes that
// follow the offset now do not continue what was delivered.
func TestTailGivesUpWhenTheFileIsRewrittenPastTheOffset(t *testing.T) {
	for name, start := range map[string]int64{"from the start": 0, "from an offset": 4} {
		t.Run(name, func(t *testing.T) {
			d := newLogDir(t)
			d.write("app.log", "one\ntwo\n")
			// Without the check Tail goes on for ever, so the context ends
			// it, and the test fails on how it ended.
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			output, done := d.tail(ctx, "app.log", start)
			waitFor(t, "the content", func() bool { return output.String() == "one\ntwo\n"[start:] })
			d.write("app.log", "a new content that is longer than the old one\n")
			if err := <-done; !errors.Is(err, ErrNoLongerThere) {
				t.Errorf("Tail ended with %v, want ErrNoLongerThere", err)
			}
			if got := output.String(); got != "one\ntwo\n"[start:] {
				t.Errorf("Tail delivered %q, want nothing of the new content after the old", got)
			}
		})
	}
}
