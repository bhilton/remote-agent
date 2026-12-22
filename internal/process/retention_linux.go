package process

import (
	"bytes"
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"errors"
	"io"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// Recovery decides whether a populated group should be released or
// terminated, and whether the runner already escalated. Any error defers
// both actions. The caller holds the original runner lock.
func (d Dir) Recovery(keep bool, grace time.Duration) (release, killed bool, err error) {
	req, err := d.ReadRequest()
	if err != nil {
		return false, false, err
	}
	if req.LeftoverChildren != "" && req.LeftoverChildren != LeftoverStop && req.LeftoverChildren != LeftoverKeep ||
		req.GraceSeconds != nil && (*req.GraceSeconds < 0 || *req.GraceSeconds > MaxGraceSeconds) ||
		req.KeepsLeftovers() != keep || req.Grace() != grace {
		return false, false, errors.New("invalid or changed cgroup recovery policy")
	}
	data, err := readOutcomeFile(d.runnerFile())
	if err != nil {
		return false, false, err
	}
	// A runner opens the journal before placement but records the start
	// afterwards. An empty file is possible even with a live command.
	var evidence recoveryJournal
	for len(data) != 0 {
		line, rest, complete := bytes.Cut(data, []byte("\n"))
		var e Event
		// Match readEvents' field names so a case variant cannot override
		// a value there while passing here as an unknown additive field.
		err := json.Unmarshal(line, &e, json.MatchCaseInsensitiveNames(true), jsonv1.MatchCaseSensitiveDelimiter(true))
		if !complete || err != nil || !evidence.accept(e, keep) {
			return false, false, errors.New("inconsistent runner journal for populated cgroup")
		}
		data = rest
	}
	// The runner's own outcome wins over a verdict, as in Load. A late
	// stop file cannot reverse a recorded exit either.
	if evidence.outcome == "" {
		v, err := d.readVerdict()
		if err != nil {
			return false, false, err
		}
		if v != nil && (v.Outcome != OutcomeInterrupted || v.Time.IsZero() ||
			v.Reason != InterruptRunnerLost && v.Reason != InterruptReboot) {
			return false, false, errors.New("inconsistent agent verdict for populated cgroup")
		}
	}
	return keep && evidence.outcome == OutcomeExited, evidence.killed, nil
}

// A symlink can hide a recorded outcome. A substituted FIFO can block
// admission and recovery while the agent checks completion under lock.
// Verify and read the same descriptor so a replacement cannot race us.
func readOutcomeFile(path string) ([]byte, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, &os.PathError{Op: "read", Path: path, Err: errors.New("expected regular process record")}
	}
	return io.ReadAll(file)
}

type recoveryJournal struct {
	started bool
	stop    string
	killed  bool
	outcome string
}

// Individual appends can fail. Accept gaps, but never duplicates, reordered
// events or contradictory fields. In particular, a kill without a stop
// can be the runner cleaning up leftovers after ordinary exit.
func (j *recoveryJournal) accept(e Event, keep bool) bool {
	if e.Format != formatVersion || e.Time.IsZero() || j.outcome != "" {
		return false
	}
	switch e.Event {
	case eventStarted:
		if j.started || j.stop != "" || j.killed || e.PID <= 0 || e.RunnerPID <= 0 {
			return false
		}
		j.started = true
		return e == Started(e.Time, e.PID, e.RunnerPID)
	case eventStopping:
		if j.stop != "" || j.killed || e.Reason != StopClient && e.Reason != StopTimeout {
			return false
		}
		j.stop = e.Reason
		return e == Stopping(e.Time, e.Reason)
	case eventKilled:
		if j.killed {
			return false
		}
		j.killed = true
		return e == Killed(e.Time)
	case eventFinished:
		j.outcome = e.Outcome
		return j.validFinish(e, keep)
	}
	return false
}

func (j recoveryJournal) validFinish(e Event, keep bool) bool {
	if e.Reason != "" || e.PID != 0 || e.RunnerPID != 0 {
		return false
	}
	switch e.Outcome {
	case OutcomeExited:
		return j.stop == "" && e.ExitCode != nil && e.Detail == "" && e.LeftoverStopped >= 0 &&
			(!keep || !j.killed && e.LeftoverStopped == 0)
	case OutcomeInterrupted:
		return j.stop == "" && (!keep || !j.killed) && e == Lost(e.Time, e.Detail)
	case OutcomeStopped:
		return j.stop != StopTimeout && e == Stopped(e.Time, StopClient, e.ExitCode)
	case OutcomeTimedOut:
		return j.stop != StopClient && e == Stopped(e.Time, StopTimeout, e.ExitCode)
	}
	// A start failure cannot explain a populated group.
	return false
}
