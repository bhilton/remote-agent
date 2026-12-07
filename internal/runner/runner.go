// Package runner is the runner role (ADR 0009): a short program that owns
// one tracked process. It starts the command with its output opened on
// files, waits for it and records what happened in the process directory.
//
// The agent starts one runner per process, detached from itself, so that
// the process is still tracked while the agent is down. The runner talks to
// nobody: everything it knows comes from request.json and everything it
// reports goes to runner.ndjson. It is kept small on purpose; features
// belong in the agent.
package runner

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"

	"github.com/bhilton/remote-agent/internal/process"
)

// Command returns the command that runs the runner role of the agent binary
// at executable for the process in dir. The cli package parses this command
// line; the two must change together.
func Command(executable string, dir process.Dir) *exec.Cmd {
	return exec.Command(executable, "runner", "--process-dir", string(dir))
}

// Run runs the process whose records are in dir and returns once its outcome
// is recorded. It returns an error only when it could record no outcome.
// Problems that do not stop it are written to log, which the agent has
// pointed at runner.log.
func Run(dir process.Dir, log io.Writer) error {
	request, err := dir.ReadRequest()
	if err != nil {
		return fmt.Errorf("runner: reading the request: %w", err)
	}
	journal, err := process.OpenJournal(dir)
	if err != nil {
		return fmt.Errorf("runner: opening the journal: %w", err)
	}
	defer journal.Close()
	if err := prepareConsole(); err != nil {
		fmt.Fprintf(log, "runner: %v\n", err)
	}

	cmd, err := start(dir, request)
	if err != nil {
		return journal.Append(process.StartFailed(now(), err.Error()))
	}
	if err := journal.Append(process.Started(now(), cmd.Process.Pid, os.Getpid())); err != nil {
		// The command runs, so the runner stays with it. The outcome may
		// still get recorded.
		fmt.Fprintf(log, "runner: recording the start: %v\n", err)
	}
	return journal.Append(outcomeOf(cmd))
}

// outcomeOf waits for the command to end and returns the event that records
// how it ended.
func outcomeOf(cmd *exec.Cmd) process.Event {
	// Wait reports an exit code other than zero as an error. That is an
	// outcome here, not a failure, and the process state holds it.
	err := cmd.Wait()
	if cmd.ProcessState == nil {
		return process.Lost(now(), "waiting for the command failed: "+err.Error())
	}
	return process.Exited(now(), exitCode(cmd.ProcessState))
}

// now is the time as records hold it: in UTC, in whole milliseconds.
func now() time.Time {
	return time.Now().UTC().Truncate(time.Millisecond)
}
