package tracker

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/internal/process"
)

func TestOutputIsReadByOffset(t *testing.T) {
	f := newFixture(t)
	p := f.start(standIn("out:0123456789"))
	f.waitFinished(p.ID)
	output := f.output(p.ID, Stdout)

	if size, err := output.Size(); err != nil || size != 10 {
		t.Fatalf("Size = %d, %v; want 10", size, err)
	}
	for offset, want := range map[int64]string{0: "0123456789", 4: "456789", 9: "9", 10: ""} {
		if got := copied(t, output, offset); got != want {
			t.Errorf("from offset %d: got %q, want %q", offset, got, want)
		}
	}
}

func TestOutputThatIsNotCaptured(t *testing.T) {
	f := newFixture(t)
	request := standIn("out:one;err:two")
	request.Capture = process.Capture{Stdout: process.CaptureFile, Stderr: process.CaptureStdout}
	p := f.start(request)
	f.waitFinished(p.ID)

	if _, err := f.Output(p.ID, Stderr); !errors.Is(err, ErrNotCaptured) {
		t.Errorf("stderr that goes to stdout: error = %v, want ErrNotCaptured", err)
	}
	if got := copied(t, f.output(p.ID, Stdout), 0); got != "onetwo" {
		t.Errorf("stdout is %q, want onetwo", got)
	}
	if _, err := f.Output("01ARYZ6S410000000000000000", Stdout); !errors.Is(err, process.ErrNotFound) {
		t.Errorf("unknown process: error = %v, want process.ErrNotFound", err)
	}
}

// A followed read delivers what is there, then what arrives, and ends
// without an error only once the process has finished and everything was
// delivered. The bytes written just before the end must not be lost.
func TestFollowDeliversEverythingAndEndsWithTheProcess(t *testing.T) {
	f := newFixture(t)
	gate := f.gate()
	p := f.start(standIn("out:first,;" + gate.await() + ";out:last"))
	output := f.output(p.ID, Stdout)

	var received lockedBuffer
	flushes := 0
	done := make(chan error, 1)
	go func() { done <- output.Follow(context.Background(), &received, 2, func() { flushes++ }, nil) }()

	waitFor(t, "the first bytes", func() bool { return received.String() == "rst," })
	select {
	case err := <-done:
		t.Fatalf("the followed read ended with %v while the process runs", err)
	case <-time.After(3 * followPollInterval):
	}

	gate.open()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("the followed read ended with %v, want no error after the process finished", err)
		}
	case <-time.After(testTimeout):
		t.Fatalf("the followed read was still open %s after the process ended", testTimeout)
	}
	if got := received.String(); got != "rst,last" {
		t.Errorf("received %q, want rst,last", got)
	}
	if flushes < 2 {
		t.Errorf("the bytes were pushed to the client %d times, want once per arrival", flushes)
	}
}

// Following a process that has already finished is a plain read of the rest.
func TestFollowOfAFinishedProcessEndsAtOnce(t *testing.T) {
	f := newFixture(t)
	p := f.start(standIn("out:all of it"))
	f.waitFinished(p.ID)

	var received lockedBuffer
	if err := f.output(p.ID, Stdout).Follow(context.Background(), &received, 0, func() {}, nil); err != nil {
		t.Fatal(err)
	}
	if got := received.String(); got != "all of it" {
		t.Errorf("received %q", got)
	}
}

// A followed read that stops before the process has finished says so with an
// error. The server turns that into a response that breaks off, which is how
// a client tells it from a complete one.
func TestFollowThatIsCutShortReturnsAnError(t *testing.T) {
	f := newFixture(t)
	gate := f.gate()
	p := f.start(standIn("out:first;" + gate.await()))

	ctx, cancel := context.WithCancel(context.Background())
	var received lockedBuffer
	done := make(chan error, 1)
	go func() { done <- f.output(p.ID, Stdout).Follow(ctx, &received, 0, func() {}, nil) }()
	waitFor(t, "the first bytes", func() bool { return received.String() == "first" })
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Error("the followed read ended without an error although the process still runs")
		}
	case <-time.After(testTimeout):
		t.Fatal("the followed read did not end with its context")
	}
}

func TestReadPrefixAfterWithdrawal(t *testing.T) {
	const id = "01ARYZ6S410000000000000000"
	store := process.NewStore(t.TempDir())
	dir := store.Dir(id)
	if err := os.Mkdir(string(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	output := &process.Output{Path: dir.StdoutFile()}
	if data, size, err := ReadPrefix(output, 10); err != nil || size != 0 || data == nil || len(data) != 0 {
		t.Fatalf("before creation: got %v, %d, %v, want an empty stream", data, size, err)
	}
	// Withdraw after lookup but before opening the capture, with no runner
	// needed to control when those two operations happen.
	if _, err := store.Withdraw(id); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadPrefix(output, 10); !errors.Is(err, process.ErrNotFound) {
		t.Errorf("after withdrawal: got %v, want process.ErrNotFound", err)
	}
}

func TestReadPrefixAfterCaptureDisappears(t *testing.T) {
	dir := process.Dir(t.TempDir())
	output := &process.Output{Path: dir.StdoutFile(), Size: 1}
	if _, _, err := ReadPrefix(output, 10); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing nonempty stream: got %v, want fs.ErrNotExist", err)
	}
}
