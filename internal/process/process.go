package process

import (
	"os"
	"time"
)

// Process is the current state of one tracked process, put together from its
// records.
type Process struct {
	ID string
	// RequestID is empty when the client gave none.
	RequestID string
	// State is one of the State constants.
	State string
	// Outcome is one of the Outcome constants, and empty until the process
	// has finished.
	Outcome string
	// ExitCode is set when the outcome is OutcomeExited.
	ExitCode *int64
	// Detail explains, for people, an outcome other than OutcomeExited.
	Detail string
	// InterruptReason says why the outcome is OutcomeInterrupted, when that
	// is known: InterruptReboot or InterruptRunnerLost.
	InterruptReason string
	// Stop describes the stop that was asked of the process. It is nil
	// when nobody asked for one and the deadline did not pass.
	Stop *Stop
	// LeftoverStopped is the number of processes the command left behind
	// when it exited and that the runner stopped.
	LeftoverStopped int
	// BootID is the boot identity of the system when the request was
	// accepted, or empty when the record holds none.
	BootID     string
	AcceptedAt time.Time
	// StartedAt and FinishedAt are zero until the process has got there.
	StartedAt  time.Time
	FinishedAt time.Time
	// PID is the process ID of the command, and zero until it has started.
	PID int
	// Argv is the command as an argument list, or empty for a script.
	Argv []string
	// ScriptFile is the absolute path of the script file, or empty.
	ScriptFile string
	Cwd        string
	Capture    Capture
	Labels     map[string]string
	// TimeoutSeconds is how long the command may run, or zero for no
	// deadline.
	TimeoutSeconds int64
	// GraceSeconds is how long the process gets to end after a graceful
	// stop request.
	GraceSeconds int64
	// LeftoverChildren is LeftoverStop or LeftoverKeep.
	LeftoverChildren string
	// Stdout and Stderr describe the files the streams are captured in. Each
	// is nil when the stream has no file of its own.
	Stdout *Output
	Stderr *Output

	// killed is true when the runner recorded that it ended something by
	// force. It becomes Stop.Forced once the events are read.
	killed bool
}

// Stop describes the stop that was asked of a process. It says that a stop
// was asked for, not that the stop is what ended the process: the outcome
// says that. A command that had exited by itself before the request reached
// the runner has OutcomeExited and still reports the stop (ADR 0031).
type Stop struct {
	// Reason is StopClient or StopTimeout.
	Reason string
	// RequestedAt is when the client asked, or when the deadline passed.
	RequestedAt time.Time
	// Forced is true when anything of the process tree was ended by force,
	// leftover processes included.
	Forced bool
}

// Output is one captured stream.
type Output struct {
	// Path is the file the stream is written to. The file does not exist
	// before the runner has opened it.
	Path string
	// Size is the number of bytes captured so far.
	Size int64
}

// Finished reports whether the process has an outcome.
func (p *Process) Finished() bool {
	return p.State == StateFinished
}

// Load reads the records in dir and returns the state they describe. It
// returns ErrNotFound when the process directory is absent.
func (d Dir) Load() (*Process, error) {
	request, err := d.ReadRequest()
	if err != nil {
		return nil, err
	}
	return d.LoadFromRequest(request)
}

// LoadFromRequest loads the remaining records using the request already
// read from this directory with ReadRequest.
func (d Dir) LoadFromRequest(request *RequestRecord) (*Process, error) {
	process := fromRequest(d, request)
	events, err := d.readEvents()
	if err != nil {
		return nil, err
	}
	for _, event := range events {
		process.apply(event)
	}
	// The runner's own record of the outcome wins over a verdict: the
	// runner saw the command end.
	if !process.Finished() {
		if err := process.applyVerdict(d); err != nil {
			return nil, err
		}
	}
	if err := process.completeStop(d); err != nil {
		return nil, err
	}
	return process, nil
}

// applyVerdict gives the process the outcome that the agent wrote for it,
// when there is one.
func (p *Process) applyVerdict(d Dir) error {
	verdict, err := d.readVerdict()
	if err != nil || verdict == nil {
		return err
	}
	p.finish(verdict.Outcome, verdict.Detail, verdict.Time)
	p.InterruptReason = verdict.Reason
	return nil
}

// completeStop reports a stop that a client asked for and that no runner
// took up, and says whether force was used.
//
// The request counts for a finished process too. A runner does not take a
// request up once the command has exited by itself, which includes the time
// it spends stopping leftover processes, and a runner that is gone takes
// nothing up. The request was answered with the stop on record all the
// same, and a stop that is on record must not disappear when the process
// finishes. A finished process is therefore not described by its events
// alone (ADR 0031).
func (p *Process) completeStop(d Dir) error {
	if p.Stop == nil {
		request, err := d.StopRequest()
		if err != nil || request == nil {
			return err
		}
		p.Stop = &Stop{Reason: StopClient, RequestedAt: request.Time}
	}
	p.Stop.Forced = p.killed
	return nil
}

func fromRequest(d Dir, request *RequestRecord) *Process {
	process := &Process{
		ID:         request.ID,
		RequestID:  request.RequestID,
		State:      StateAccepted,
		BootID:     request.BootID,
		AcceptedAt: request.AcceptedAt,
		Argv:       request.Argv,
		Cwd:        request.Cwd,
		Capture:    request.Capture,
		Labels:     request.Labels,
		// A record written before these fields existed means what the
		// defaults mean.
		TimeoutSeconds:   request.TimeoutSeconds,
		GraceSeconds:     int64(request.Grace() / time.Second),
		LeftoverChildren: LeftoverStop,
	}
	if request.KeepsLeftovers() {
		process.LeftoverChildren = LeftoverKeep
	}
	if request.ScriptFile != "" {
		process.ScriptFile = d.ScriptFile(request.ScriptFile)
	}
	if request.Capture.Stdout == CaptureFile {
		process.Stdout = outputAt(d.StdoutFile())
	}
	if request.Capture.Stderr == CaptureFile {
		process.Stderr = outputAt(d.StderrFile())
	}
	return process
}

func outputAt(path string) *Output {
	output := &Output{Path: path}
	if info, err := os.Stat(path); err == nil {
		output.Size = info.Size()
	}
	return output
}

// apply moves the process on by one event of the runner. An event with a
// name this version does not know is left out, so that a newer runner can
// record more.
func (p *Process) apply(event Event) {
	switch event.Event {
	case eventStarted:
		p.State = StateRunning
		p.StartedAt = event.Time
		p.PID = event.PID
	case eventStopping:
		p.Stop = &Stop{Reason: event.Reason, RequestedAt: event.Time}
	case eventKilled:
		// The stop that this belongs to may not be known yet: leftover
		// processes of a command that exited by itself are killed without a
		// "stopping" event, and a stop request for such a process is read
		// after the events. completeStop puts the two together.
		p.killed = true
	case eventFinished:
		p.finish(event.Outcome, event.Detail, event.Time)
		p.ExitCode = event.ExitCode
		p.LeftoverStopped = event.LeftoverStopped
	}
}

func (p *Process) finish(outcome, detail string, at time.Time) {
	p.State = StateFinished
	p.Outcome = outcome
	p.Detail = detail
	p.FinishedAt = at
}
