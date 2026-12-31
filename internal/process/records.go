package process

import "time"

// formatVersion is written into every record. It changes only when a record
// can no longer be read by the rules in the package comment, which lets a
// reader refuse a record instead of misreading it.
const formatVersion = 2

// States of a process.
const (
	// StateAccepted means the request is on disk and no start of the
	// command is on record yet. The runner records the start after it
	// starts the command, so the command may already run.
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
	// OutcomeStartFailed means the command could not be started, so it did
	// not run.
	OutcomeStartFailed = "start_failed"
	// OutcomeInterrupted means the system restarted or the runner was lost
	// before the process finished, so its exit status is not known. It says
	// nothing about whether the command was started.
	OutcomeInterrupted = "interrupted"
	// OutcomeStopped means the process was stopped because a client asked.
	OutcomeStopped = "stopped"
	// OutcomeTimedOut means the process was stopped because it ran longer
	// than its request allowed.
	OutcomeTimedOut = "timed_out"
)

// Reasons for a stop.
const (
	// StopClient means a client asked for the stop.
	StopClient = "client"
	// StopTimeout means the process passed its deadline.
	StopTimeout = "timeout"
)

// Reasons for the outcome OutcomeInterrupted.
const (
	// InterruptReboot means the system was restarted before the process
	// finished.
	InterruptReboot = "reboot"
	// InterruptRunnerLost means the runner ended without recording an
	// outcome while the system kept running.
	InterruptRunnerLost = "runner_lost"
)

// What happens to processes that a command started and that still run when
// it exits (ADR 0018).
const (
	// LeftoverStop stops them. It is the default.
	LeftoverStop = "stop"
	// LeftoverKeep leaves them running.
	LeftoverKeep = "keep"
)

// DefaultGraceSeconds is how long a process gets to end after a graceful
// stop request when its start request names no grace period.
const DefaultGraceSeconds = 10

// Events in runner.ndjson.
const (
	eventStarted = "started"
	// eventStopping is recorded when the runner begins to stop the process.
	eventStopping = "stopping"
	// eventKilled records the runner's decision to escalate.
	eventKilled   = "killed"
	eventFinished = "finished"
)

// RequestRecord is request.json: what was asked for, with the defaults
// filled in. The agent writes it once, before it starts the runner.
type RequestRecord struct {
	Format int    `json:"format"`
	ID     string `json:"id"`
	// RequestID and Fingerprint let a repeated request be recognized after
	// an agent restart.
	RequestID   string    `json:"request_id"`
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
	// BootID is the boot identity of the system when the request was
	// accepted (ADR 0023). A record written before boot identities existed
	// has none.
	BootID string `json:"boot_id,omitempty"`
	// RunnerVersion is the selected release, empty when unknown.
	// Only the runner checks it against its own build (ADR 0009).
	RunnerVersion string `json:"runner_version"`
	// TimeoutSeconds is how long the command may run. Zero means it has no
	// deadline.
	TimeoutSeconds int64 `json:"timeout_seconds,omitempty"`
	// GraceSeconds is how long the process gets to end after a graceful stop
	// request. It is a pointer because zero is a value of its own: no
	// graceful request at all.
	GraceSeconds *int64 `json:"grace_seconds,omitempty"`
	// LeftoverChildren is LeftoverStop or LeftoverKeep.
	LeftoverChildren string `json:"leftover_children,omitempty"`
}

// Timeout returns how long the command may run, or zero when it has no
// deadline.
func (r *RequestRecord) Timeout() time.Duration {
	return time.Duration(r.TimeoutSeconds) * time.Second
}

// Grace returns how long the process gets to end after a graceful stop
// request.
func (r *RequestRecord) Grace() time.Duration {
	if r.GraceSeconds == nil {
		return DefaultGraceSeconds * time.Second
	}
	return time.Duration(*r.GraceSeconds) * time.Second
}

// KeepsLeftovers reports whether processes the command leaves behind are to
// be kept running.
func (r *RequestRecord) KeepsLeftovers() bool {
	return r.LeftoverChildren == LeftoverKeep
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
	// Reason is in the "stopping" event: StopClient or StopTimeout.
	Reason string `json:"reason,omitempty"`
	// Outcome, ExitCode, Detail and LeftoverStopped are in the "finished"
	// event.
	Outcome  string `json:"outcome,omitempty"`
	ExitCode *int64 `json:"exit_code,omitempty"`
	Detail   string `json:"detail,omitempty"`
	// LeftoverStopped is the best-effort count before cleanup (ADR 0031).
	LeftoverStopped int `json:"leftover_children_stopped,omitempty"`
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

// Stopping returns the event a runner records when it begins to stop the
// process. reason is StopClient or StopTimeout. at is when the stop was
// asked for: the time of the client's request, or the moment the deadline
// passed.
func Stopping(at time.Time, reason string) Event {
	return Event{Format: formatVersion, Event: eventStopping, Time: at, Reason: reason}
}

// Killed returns the escalation event. Record it before requesting force
// so recovery can skip a second grace period after a crash (ADR 0052).
// The runner still requests force if the write fails.
func Killed(at time.Time) Event {
	return Event{Format: formatVersion, Event: eventKilled, Time: at}
}

// Stopped returns the event a runner records when a stop has run its
// course. The outcome follows from the reason of the stop. exitCode is nil
// when the runner cannot attribute a status to the command (ADR 0014).
func Stopped(at time.Time, reason string, exitCode *int64) Event {
	outcome := OutcomeStopped
	if reason == StopTimeout {
		outcome = OutcomeTimedOut
	}
	return Event{Format: formatVersion, Event: eventFinished, Time: at, Outcome: outcome, ExitCode: exitCode}
}

// Verdict is verdict.json: the outcome of a process whose runner did not
// record one. The agent writes it.
type Verdict struct {
	Format  int       `json:"format"`
	Time    time.Time `json:"time"`
	Outcome string    `json:"outcome"`
	Detail  string    `json:"detail"`
	// Reason says why the outcome is OutcomeInterrupted: InterruptReboot or
	// InterruptRunnerLost. It is empty for every other outcome.
	Reason string `json:"reason,omitempty"`
}

// StopRequest is control/stop.json: the agent asks the runner to stop the
// process. The runner acts on the file being there; its content is for the
// agent, which reports a stop that the runner has not taken up yet.
type StopRequest struct {
	Format int       `json:"format"`
	Time   time.Time `json:"time"`
}

// Lost returns the event a runner records when the command ran but its exit
// status could not be collected. detail says why, for people.
func Lost(at time.Time, detail string) Event {
	return Event{Format: formatVersion, Event: eventFinished, Time: at, Outcome: OutcomeInterrupted, Detail: detail}
}
