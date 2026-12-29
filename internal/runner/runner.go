// Package runner is the runner role (ADR 0009): a short program that owns
// one tracked process. It starts the command with its output opened on
// files, waits for it, stops it when its deadline passes or a client asks,
// and records what happened in the process directory.
//
// The agent starts one runner per process, detached from itself, so that
// the process is still tracked, and its deadline still enforced, while the
// agent is down. The runner talks to nobody: what it knows comes from
// request.json and from the files the agent puts in control/, and what it
// reports goes to runner.ndjson. It is kept small on purpose; features
// belong in the agent.
package runner

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/bhilton/remote-agent/internal/buildinfo"
	"github.com/bhilton/remote-agent/internal/process"
)

const (
	// lockRetryFor is how long a runner tries to take the runner lock. An
	// agent holds the lock for a moment while it looks whether a runner is
	// alive, and a runner that starts in that moment must not give up.
	lockRetryFor = 5 * time.Second
	// lockRetryPause is the pause between two tries.
	lockRetryPause = 20 * time.Millisecond
)

// Command returns the command that runs the runner role of the agent binary
// at executable for the process in dir. The cli package parses this command
// line; the two must change together.
func Command(executable string, dir process.Dir, containment string) *exec.Cmd {
	return exec.Command(executable, "runner", "--process-dir", string(dir), "--containment", containment)
}

// Run runs the process whose records are in dir and returns once its outcome
// is recorded. It returns an error only when it could record no outcome.
// Problems that do not stop it are written to log, which the agent has
// pointed at runner.log.
func Run(dir process.Dir, log io.Writer) error {
	if strings.Contains(string(dir), "TestWaitingClient") {
		defer func() {
			if pj == nil {
				return
			}
			fmt.Fprintf(log, "append=%d write=%d sync=%d closed=%d sync_us=%d", pj.Begin.UnixMicro(), pj.Write.UnixMicro(), pj.Sync.UnixMicro(), time.Now().UnixMicro(), pj.Sync.Sub(pj.Write).Microseconds())
		}()
	}
	lock, err := takeLock(dir)
	if err != nil {
		// Without filesystem locks the agent also leaves this process alone.
		// Cgroup recovery requires the lock and refuses this fallback.
		fmt.Fprintf(log, "runner: taking the runner lock: %v\n", err)
	} else {
		defer lock.Close()
	}
	return runProcess(dir, log, launchDefault, lock, dir.HasVerdict())
}

var pj *process.Journal

func runProcess(dir process.Dir, log io.Writer, launch launcher, lock *os.File, settled bool) error {
	// An agent that found no runner for the process has given it an outcome
	// while it held the lock. The process is over then, and starting the
	// command now would run something that is already reported as not
	// running.
	if settled {
		fmt.Fprintln(log, "runner: an agent has already recorded an outcome for the process; the command is not started")
		return nil
	}
	request, err := dir.ReadRequest()
	if err != nil {
		return fmt.Errorf("runner: reading the request: %w", err)
	}
	journal, err := process.OpenJournal(dir)
	if err != nil {
		return fmt.Errorf("runner: opening the journal: %w", err)
	}
	if strings.Contains(string(dir), "TestWaitingClient") {
		pj = journal
	}
	defer journal.Close()
	if err := prepareConsole(); err != nil {
		fmt.Fprintf(log, "runner: %v\n", err)
	}
	run := &run{lock: lock, dir: dir, request: request, journal: journal, log: log}
	return journal.Append(run.outcome(launch))
}

// takeLock takes the runner lock, which tells agents that this runner is
// alive (ADR 0029), and returns its file.
func takeLock(dir process.Dir) (*os.File, error) {
	deadline := time.Now().Add(lockRetryFor)
	for {
		lock, err := dir.RunnerLock(true)
		if !errors.Is(err, process.ErrLocked) || time.Now().After(deadline) {
			return lock, err
		}
		time.Sleep(lockRetryPause)
	}
}

// run is one process in the hands of its runner.
type run struct {
	lock    *os.File
	dir     process.Dir
	request *process.RequestRecord
	journal *process.Journal
	log     io.Writer
}

// outcome starts the command, stays with it until it and what it started
// are gone, and returns the event that records how it ended.
func (r *run) outcome(launch launcher) process.Event {
	// A stop that was asked for before the command was started is carried
	// out by not starting it.
	if r.dir.StopRequested() {
		r.record(process.Stopping(r.stopRequestedAt(), process.StopClient))
		return process.Stopped(now(), process.StopClient, nil)
	}
	if r.request.RunnerVersion == "" || r.request.RunnerVersion != buildinfo.Version {
		return process.StartFailed(now(), "runner version is missing or does not match the selected release")
	}
	cmd, tree, err := r.start(launch)
	if err != nil {
		return process.StartFailed(now(), err.Error())
	}
	defer tree.close()
	// When this cannot be recorded the command runs all the same, so the
	// runner stays with it. The outcome may still get recorded.
	r.record(process.Started(now(), cmd.Process.Pid, os.Getpid()))
	return r.supervise(cmd, tree)
}

// record adds an event that the runner can go on without.
func (r *run) record(event process.Event) {
	if err := r.journal.Append(event); err != nil {
		fmt.Fprintf(r.log, "runner: recording the event %q: %v\n", event.Event, err)
	}
}

// now is the time as records hold it: in UTC, in whole milliseconds.
func now() time.Time {
	return time.Now().UTC().Truncate(time.Millisecond)
}
