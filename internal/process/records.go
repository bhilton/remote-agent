package process

import "time"

// formatVersion is written into every record. It changes only when a record
// can no longer be read by the rules in the package comment, which lets a
// reader refuse a record instead of misreading it.
const formatVersion = 1

// States of a process.
const (
	// StateAccepted means the request is on disk and the command has not
	// been started yet.
	StateAccepted = "accepted"
	// StateRunning means the command was started and has not ended.
	StateRunning = "running"
	// StateFinished means the process has an outcome.
	StateFinished = "finished"
)

// Outcomes of a finished process.
const (
	// OutcomeExited means the command ended by itself.
	OutcomeExited = "exited"
	// OutcomeStartFailed means the command could not be started.
	OutcomeStartFailed = "start_failed"
	// OutcomeInterrupted means the runner was lost while the command ran, so
	// its exit status is not known.
	OutcomeInterrupted = "interrupted"
)

// Events in runner.ndjson.
const (
	eventStarted  = "started"
	eventFinished = "finished"
)

// RequestRecord is request.json: what was asked for, with the defaults
// filled in. The agent writes it once, before it starts the runner.
type RequestRecord struct {
	Format int    `json:"format"`
	ID     string `json:"id"`
	// RequestID and Fingerprint let a repeated request be recognized after
	// an agent restart.
	RequestID   string    `json:"request_id,omitempty"`
	Fingerprint string    `json:"fingerprint"`
	AcceptedAt  time.Time `json:"accepted_at"`
	// Argv is the command as an argument list. It is empty when the command
	// is a script.
	Argv []string `json:"argv,omitempty"`
	// ScriptFile names the file in the process directory that holds the
	// command text. The runner passes it to the platform's shell.
	ScriptFile string            `json:"script_file,omitempty"`
	Cwd        string            `json:"cwd,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
	Capture    Capture           `json:"capture"`
	Labels     map[string]string `json:"labels,omitempty"`
}

// Event is one line of runner.ndjson.
type Event struct {
	Format int       `json:"format"`
	Event  string    `json:"event"`
	Time   time.Time `json:"time"`
	// PID is the process ID of the command and RunnerPID that of the runner.
	// Both are in the "started" event.
	PID       int `json:"pid,omitempty"`
	RunnerPID int `json:"runner_pid,omitempty"`
	// Outcome, ExitCode and Detail are in the "finished" event.
	Outcome  string `json:"outcome,omitempty"`
	ExitCode *int64 `json:"exit_code,omitempty"`
	Detail   string `json:"detail,omitempty"`
}

// Started returns the event a runner records when the command runs.
func Started(at time.Time, pid, runnerPID int) Event {
	return Event{Format: formatVersion, Event: eventStarted, Time: at, PID: pid, RunnerPID: runnerPID}
}

// Exited returns the event a runner records when the command has ended.
func Exited(at time.Time, exitCode int64) Event {
	return Event{Format: formatVersion, Event: eventFinished, Time: at, Outcome: OutcomeExited, ExitCode: &exitCode}
}

// StartFailed returns the event a runner records when it could not start the
// command. detail says why, for people.
func StartFailed(at time.Time, detail string) Event {
	return Event{Format: formatVersion, Event: eventFinished, Time: at, Outcome: OutcomeStartFailed, Detail: detail}
}

// Verdict is verdict.json: the outcome of a process whose runner did not
// record one. The agent writes it.
type Verdict struct {
	Format  int       `json:"format"`
	Time    time.Time `json:"time"`
	Outcome string    `json:"outcome"`
	Detail  string    `json:"detail"`
}

// Lost returns the event a runner records when the command ran but its exit
// status could not be collected. detail says why, for people.
func Lost(at time.Time, detail string) Event {
	return Event{Format: formatVersion, Event: eventFinished, Time: at, Outcome: OutcomeInterrupted, Detail: detail}
}
