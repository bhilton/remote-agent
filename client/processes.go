package client

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// States of a process.
const (
	// StateAccepted means the request is recorded and the command has not
	// been started yet.
	StateAccepted = "accepted"
	// StateRunning means the command was started and has not ended.
	StateRunning = "running"
	// StateFinished means the process has an outcome.
	StateFinished = "finished"
)

// Outcomes of a finished process. Later versions of the agent add outcomes,
// so a client must expect values that are not listed here.
const (
	// OutcomeExited means the command ended by itself. ExitCode is set.
	OutcomeExited = "exited"
	// OutcomeStartFailed means the command could not be started.
	OutcomeStartFailed = "start_failed"
	// OutcomeInterrupted means the runner that owned the process was lost,
	// so the exit code is not known.
	OutcomeInterrupted = "interrupted"
)

// Where a standard stream of a process goes.
const (
	// CaptureFile records the stream in a file. It is the default.
	CaptureFile = "file"
	// CaptureDiscard throws the stream away.
	CaptureDiscard = "discard"
	// CaptureStdout, for stderr only, sends it wherever stdout goes, so that
	// both streams are in one file in the order they were written.
	CaptureStdout = "stdout"
)

// Capture says where stdout and stderr of a process go. An empty value means
// CaptureFile.
type Capture struct {
	Stdout string `json:"stdout,omitempty"`
	Stderr string `json:"stderr,omitempty"`
}

// StartRequest describes a process to start. Exactly one of Argv and Script
// must be set.
type StartRequest struct {
	// RequestID makes the request safe to repeat: a second request with the
	// same ID returns the process the first one started. Use a new random
	// value, such as a UUID, for every process.
	RequestID string `json:"request_id,omitempty"`
	// Argv is the program and its arguments. It is run directly, with no
	// shell.
	Argv []string `json:"argv,omitempty"`
	// Script is shell text of any length. The agent runs it with the
	// platform's shell, cmd.exe on Windows and bash elsewhere, without
	// parsing it.
	Script string `json:"script,omitempty"`
	// Cwd is the working directory, as an absolute path on the agent's
	// machine. Empty means the agent's own working directory.
	Cwd string `json:"cwd,omitempty"`
	// Env is added to the agent's environment for this process.
	Env map[string]string `json:"env,omitempty"`
	// Capture says where stdout and stderr go. Nil records both in files.
	Capture *Capture `json:"capture,omitempty"`
	// Labels are stored and returned unchanged.
	Labels map[string]string `json:"labels,omitempty"`
}

// Process is a tracked process as the agent reports it.
type Process struct {
	// ID is the agent's ID for the process.
	ID string `json:"id"`
	// RequestID is the RequestID of the start request, if it had one.
	RequestID string `json:"request_id"`
	// State is StateAccepted, StateRunning or StateFinished.
	State string `json:"state"`
	// Outcome says how a finished process ended. It is empty before that.
	Outcome string `json:"outcome"`
	// ExitCode is the exit code of the command. It is nil unless the outcome
	// is OutcomeExited.
	ExitCode *int64 `json:"exit_code"`
	// Detail explains, for people, an outcome other than OutcomeExited.
	Detail string `json:"detail"`
	// AcceptedAt is when the agent recorded the request.
	AcceptedAt time.Time `json:"accepted_at"`
	// StartedAt is when the command was started, or nil.
	StartedAt *time.Time `json:"started_at"`
	// FinishedAt is when the process got its outcome, or nil.
	FinishedAt *time.Time `json:"finished_at"`
	// PID is the process ID of the command, or zero before it has started.
	PID int `json:"pid"`
	// Argv is the command, when it was given as an argument list.
	Argv []string `json:"argv"`
	// ScriptFile is the path, on the agent's machine, of the file that holds
	// the command text, when the command was given as a script.
	ScriptFile string `json:"script_file"`
	// Cwd is the working directory, when the request named one.
	Cwd string `json:"cwd"`
	// Capture says where stdout and stderr go.
	Capture Capture `json:"capture"`
	// Labels are the labels of the start request.
	Labels map[string]string `json:"labels"`
	// Stdout and Stderr describe the captured streams. Each is nil when the
	// stream is not captured in a file of its own.
	Stdout *CapturedOutput `json:"stdout"`
	Stderr *CapturedOutput `json:"stderr"`
}

// CapturedOutput describes one captured stream.
type CapturedOutput struct {
	// Size is the number of bytes captured so far.
	Size int64 `json:"size"`
}

// StartProcess starts a process (POST /v1/processes). It returns as soon as
// the agent has recorded the request, which is normally before the command
// runs. created is false when the request repeated an earlier one with the
// same RequestID; the process is then the one that request started.
//
// A command that cannot be started is not an error here: the process
// finishes with OutcomeStartFailed.
func (c *Client) StartProcess(ctx context.Context, request StartRequest) (p *Process, created bool, err error) {
	var started Process
	status, err := c.doJSON(ctx, http.MethodPost, "/v1/processes", nil, request, &started)
	if err != nil {
		return nil, false, err
	}
	return &started, status == http.StatusCreated, nil
}

// ProcessFilter selects processes in a list. The zero value selects all.
type ProcessFilter struct {
	// State, when not empty, selects processes in that state.
	State string
	// Labels selects processes that carry every one of these labels.
	Labels map[string]string
}

// Processes lists the processes the agent has records of, oldest first
// (GET /v1/processes).
func (c *Client) Processes(ctx context.Context, filter ProcessFilter) ([]Process, error) {
	query := url.Values{}
	if filter.State != "" {
		query.Set("state", filter.State)
	}
	for name, value := range filter.Labels {
		query.Add("label", name+"="+value)
	}
	var list struct {
		Processes []Process `json:"processes"`
	}
	if err := c.getJSON(ctx, "/v1/processes", query, &list); err != nil {
		return nil, err
	}
	return list.Processes, nil
}

// Process returns the process with the given ID as it is now
// (GET /v1/processes/{id}).
func (c *Client) Process(ctx context.Context, id string) (*Process, error) {
	var p Process
	if err := c.getJSON(ctx, "/v1/processes/"+url.PathEscape(id), nil, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// WaitProcess waits for the process to finish, for at most timeout, and
// returns the process as it is then (GET /v1/processes/{id}?wait=finished).
// The agent answers within one second of the process finishing.
//
// When the timeout passes first, the returned process is not finished, and
// the caller calls WaitProcess again. The timeout is sent in whole seconds,
// rounded up, and the agent accepts at most one hour. The HTTP client must
// allow a request to take that long.
func (c *Client) WaitProcess(ctx context.Context, id string, timeout time.Duration) (*Process, error) {
	seconds := int64((timeout + time.Second - 1) / time.Second)
	query := url.Values{"wait": {"finished"}, "timeout": {strconv.FormatInt(max(seconds, 0), 10)}}
	var p Process
	if err := c.getJSON(ctx, "/v1/processes/"+url.PathEscape(id), query, &p); err != nil {
		return nil, err
	}
	return &p, nil
}
