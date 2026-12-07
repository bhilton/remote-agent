package tracker

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/internal/process"
)

// testTimeout is how long a test waits for something that should take
// milliseconds. It is long because hosted CI machines can stall for seconds.
const testTimeout = 30 * time.Second

// lockedBuffer is a buffer that a test reads while something else writes.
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

// fixture is a tracker over a store of its own, with the agent's log kept
// for the test to read.
type fixture struct {
	t *testing.T
	*Tracker
	root string
	log  *lockedBuffer
	// gates and started are what the test's end has to deal with.
	gates   []*gate
	started []string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	return fixtureAt(t, filepath.Join(t.TempDir(), "processes"), "")
}

// fixtureAt returns a tracker over the store at root, as an agent that
// starts on existing state gets one.
func fixtureAt(t *testing.T, root, fault string) *fixture {
	t.Helper()
	return fixtureWith(t, root, func(opts *Options) { opts.RunnerCommand = runnerCommand(fault) })
}

// fixtureWith returns a tracker over the store at root, built from options
// that the test has changed.
func fixtureWith(t *testing.T, root string, change func(*Options)) *fixture {
	t.Helper()
	log := &lockedBuffer{}
	opts := Options{
		Store:         process.NewStore(root),
		Log:           slog.New(slog.NewJSONHandler(log, nil)),
		RunnerCommand: runnerCommand(""),
	}
	change(&opts)
	tracker, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, Tracker: tracker, root: root, log: log}
	t.Cleanup(f.settle)
	return f
}

// settle lets every process of the test end and waits until it has. A test
// that fails must not leave a process directory in use: on Windows the
// temporary directory could then not be removed.
func (f *fixture) settle() {
	for _, g := range f.gates {
		g.open()
	}
	for _, id := range f.started {
		_, _ = f.Wait(context.Background(), id, testTimeout)
	}
}

func (f *fixture) start(request *process.Request) *process.Process {
	f.t.Helper()
	p, created, err := f.Start(request)
	if err != nil {
		f.t.Fatalf("Start: %v", err)
	}
	if !created {
		f.t.Fatal("Start reports a repeated request for a new one")
	}
	f.started = append(f.started, p.ID)
	return p
}

func (f *fixture) waitFinished(id string) *process.Process {
	f.t.Helper()
	p, err := f.Wait(context.Background(), id, testTimeout)
	if err != nil {
		f.t.Fatalf("Wait: %v", err)
	}
	if !p.Finished() {
		f.t.Fatalf("the process is still %s after %s", p.State, testTimeout)
	}
	return p
}

// waitRunning polls until the command of the process runs.
func (f *fixture) waitRunning(id string) *process.Process {
	f.t.Helper()
	deadline := time.Now().Add(testTimeout)
	for {
		p, err := f.Get(id)
		if err != nil {
			f.t.Fatalf("Get: %v", err)
		}
		if p.State != process.StateAccepted {
			return p
		}
		if time.Now().After(deadline) {
			f.t.Fatalf("the process was not started within %s", testTimeout)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// runnerPID reads the process ID of the runner from its records.
func (f *fixture) runnerPID(id string) int {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join(f.root, id, "runner.ndjson"))
	if err != nil {
		f.t.Fatal(err)
	}
	var started struct {
		RunnerPID int `json:"runner_pid"`
	}
	first, _, _ := strings.Cut(string(data), "\n")
	if err := json.Unmarshal([]byte(first), &started); err != nil || started.RunnerPID == 0 {
		f.t.Fatalf("the first record %q names no runner: %v", first, err)
	}
	return started.RunnerPID
}

func (f *fixture) output(id, stream string) *Output {
	f.t.Helper()
	output, err := f.Output(id, stream)
	if err != nil {
		f.t.Fatalf("Output: %v", err)
	}
	return output
}

// gate holds a command stand-in at an "await" step until the test opens it.
type gate struct {
	t    *testing.T
	path string
	once sync.Once
}

// gate returns a new gate. It is opened at the end of the test at the
// latest.
func (f *fixture) gate() *gate {
	f.t.Helper()
	g := &gate{t: f.t, path: filepath.Join(f.t.TempDir(), "gate")}
	f.gates = append(f.gates, g)
	return g
}

// await is the step that waits for the gate.
func (g *gate) await() string {
	return "await:" + g.path
}

func (g *gate) open() {
	g.once.Do(func() {
		if err := os.WriteFile(g.path, nil, 0o600); err != nil {
			g.t.Errorf("opening the gate: %v", err)
		}
	})
}

func requireExited(t *testing.T, p *process.Process, code int64) {
	t.Helper()
	if p.Outcome != process.OutcomeExited || p.ExitCode == nil || *p.ExitCode != code {
		t.Fatalf("outcome %q with exit code %v (%s), want exited with %d", p.Outcome, p.ExitCode, p.Detail, code)
	}
}

// copied returns the captured bytes from offset to the end.
func copied(t *testing.T, output *Output, offset int64) string {
	t.Helper()
	size, err := output.Size()
	if err != nil {
		t.Fatal(err)
	}
	var buffer bytes.Buffer
	if err := output.Copy(&buffer, offset, size-offset); err != nil {
		t.Fatal(err)
	}
	return buffer.String()
}

// waitFor polls until the condition holds.
func waitFor(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(testTimeout)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("%s did not happen within %s", what, testTimeout)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
