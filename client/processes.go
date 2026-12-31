package client

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// States of a process.
const (
	// StateAccepted means the request is recorded and no start of the
	// command is on record yet.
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
	// OutcomeStopped means a client asked for the process to be stopped.
	OutcomeStopped = "stopped"
	// OutcomeTimedOut means the process passed its deadline and was
	// stopped.
	OutcomeTimedOut = "timed_out"
	// OutcomeStartFailed means the command could not be started, so it did
	// not run.
	OutcomeStartFailed = "start_failed"
	// OutcomeInterrupted means the system was restarted or the runner that
	// owned the process was lost, so the exit code is not known.
	// InterruptReason says which. A process that has this outcome and a
	// nil StartedAt has no start on record. Its command may have run
	// to completion if a full disk prevented both journal writes.
	OutcomeInterrupted = "interrupted"
)

// Cleanup dispositions of a finished Linux cgroup command.
const (
	// CleanupConfirmed means the agent verified that managed work is gone.
	CleanupConfirmed = "confirmed"
	// CleanupReleased means the agent intentionally released kept children.
	CleanupReleased = "released"
	// CleanupUnconfirmed means neither disposition has been established yet.
	CleanupUnconfirmed = "unconfirmed"
)

// Reasons for the stop of a process.
const (
	// StopReasonClient means a client asked for the stop.
	StopReasonClient = "client"
	// StopReasonTimeout means the deadline of the process passed.
	StopReasonTimeout = "timeout"
)

// Reasons for the outcome OutcomeInterrupted. Later versions of the agent
// add reasons.
const (
	// InterruptReboot means the system was restarted while the process had
	// not finished.
	InterruptReboot = "reboot"
	// InterruptRunnerLost means the runner that owned the process ended
	// without recording an outcome and the agent could not establish a
	// reboot, including when a boot identity was unavailable.
	InterruptRunnerLost = "runner_lost"
)

// What happens to the processes that a command leaves behind when it ends.
const (
	// LeftoverStop asks the runner to stop remaining children.
	// It is the default.
	LeftoverStop = "stop"
	// LeftoverKeep leaves them running. They are no longer tracked.
	LeftoverKeep = "keep"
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
	// ExpectedInstanceID is the InstanceID inspected for this command.
	// Required even without a RequestID. Preserve it across all retries.
	ExpectedInstanceID string `json:"expected_instance_id"`
	// RequestID deduplicates identical starts while the intended target
	// retains the record. Use a new random value, such as a UUID, for
	// every process.
	RequestID string `json:"request_id,omitempty"`
	// Argv is the program and its arguments. It is run directly, with no
	// shell. A program named without a directory is looked up in the
	// agent's PATH, so the agent refuses such a name in a request whose Env
	// sets PATH (or PATHEXT on Windows): give the full path, or use Script.
	Argv []string `json:"argv,omitempty"`
	// Script is shell text of any length. The agent runs it with the
	// platform's shell, cmd.exe on Windows and bash elsewhere, without
	// parsing it.
	Script string `json:"script,omitempty"`
	// Cwd is the working directory, as an absolute path on the agent's
	// machine. Empty means the agent's own working directory. On Unix a
	// supplied Cwd determines the initial PWD unless Env sets it explicitly,
	// even to an empty string. Windows scripts require an absolute
	// drive-letter path, including when inherited, or finish with start_failed.
	Cwd string `json:"cwd,omitempty"`
	// Env is added to the agent's environment for this process. A PATH in
	// it is what the process runs with and what the shell of a Script
	// searches; it is not where the agent looks for the program of Argv.
	Env map[string]string `json:"env,omitempty"`
	// Capture says where stdout and stderr go. Nil records both in files.
	Capture *Capture `json:"capture,omitempty"`
	// Labels are stored and returned unchanged.
	Labels map[string]string `json:"labels,omitempty"`
	// TimeoutSeconds is the deadline: how long the command may run, counted
	// from its start. A process that is still running then is stopped and
	// finishes with OutcomeTimedOut. Zero means no deadline.
	TimeoutSeconds int64 `json:"timeout_seconds,omitempty"`
	// GraceSeconds is how long the runner allows for graceful termination
	// before escalating to force. Nil uses the default of 10 seconds.
	// Seconds(0) skips the graceful request.
	GraceSeconds *int64 `json:"grace_seconds,omitempty"`
	// LeftoverChildren is LeftoverStop or LeftoverKeep. Empty means
	// LeftoverStop.
	LeftoverChildren string `json:"leftover_children,omitempty"`
}

// Seconds returns a pointer to n, for StartRequest.GraceSeconds.
func Seconds(n int64) *int64 { return &n }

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
	// Cleanup can change after completion. Empty or unknown values give
	// no assurance that the command's tree is gone.
	Cleanup string `json:"cleanup,omitempty"`
	// ExitCode is the exit code of the command. It is set when the outcome
	// is OutcomeExited, and for OutcomeStopped and OutcomeTimedOut when the
	// command ended before force, even if children required force. It is nil
	// if the command's status cannot be distinguished from a forced exit
	// or no command exit code is available.
	ExitCode *int64 `json:"exit_code"`
	// Detail explains, for people, an outcome other than OutcomeExited.
	// The agent returns up to 64 KiB of UTF-8 text, marking any omitted
	// middle. The complete diagnostic stays in the process records.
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
	// TimeoutSeconds is the deadline of the process, or zero when it has
	// none.
	TimeoutSeconds int64 `json:"timeout_seconds"`
	// GraceSeconds is how long the process has to end after it was asked
	// to.
	GraceSeconds int64 `json:"grace_seconds"`
	// LeftoverChildren is LeftoverStop or LeftoverKeep.
	LeftoverChildren string `json:"leftover_children"`
	// Stop describes the stop that was asked of the process. It is set from
	// the moment a client asks for the stop or the deadline passes, and
	// stays set on the finished process. It is nil otherwise.
	Stop *Stop `json:"stop"`
	// LeftoverChildrenStopped is the runner's best-effort count of tracked
	// processes before cleanup after ordinary exit. It is zero unless
	// Outcome is OutcomeExited and LeftoverChildren is LeftoverStop.
	// The count cannot establish whether cleanup succeeded.
	LeftoverChildrenStopped int `json:"leftover_children_stopped"`
	// InterruptReason says why the outcome is OutcomeInterrupted:
	// InterruptReboot or InterruptRunnerLost. It is empty otherwise.
	InterruptReason string `json:"interrupt_reason"`
}

// Stop describes the stop that was asked of a process. It says that a stop
// was asked for; Process.Outcome says how the process ended. A process whose
// command had ended by itself before the stop reached it has OutcomeExited
// and still reports the stop.
type Stop struct {
	// Reason is StopReasonClient or StopReasonTimeout.
	Reason string `json:"reason"`
	// RequestedAt is when the stop was asked for or the deadline passed.
	RequestedAt time.Time `json:"requested_at"`
	// Forced reports whether this observation includes the runner's
	// decision to escalate to force, including during leftover cleanup.
	// The decision precedes the OS call and its recording can fail.
	// Neither value proves how a process exited or that the tree is gone.
	Forced bool `json:"forced"`
}

// CapturedOutput describes one captured stream.
type CapturedOutput struct {
	// Size is the number of bytes captured so far.
	Size int64 `json:"size"`
	// Data holds the first 64 KiB at most. It is nil unless requested.
	Data []byte `json:"data"`
	// More reports whether the snapshot contained bytes beyond Data.
	More bool `json:"more"`
}

// ProcessOptions controls the response to a start or lookup. Changing these
// options on a repeat does not change the identity of the request.
type ProcessOptions struct {
	// Wait asks for the process when finished or the wait expires.
	Wait bool
	// WaitTimeout applies only with Wait. Zero uses the server default
	// of one minute. Positive durations round up to seconds, at most one hour.
	WaitTimeout time.Duration
	// IncludeOutput asks for the first 64 KiB of each captured stream.
	IncludeOutput bool
}

func (opts ProcessOptions) query() (url.Values, error) {
	if opts.WaitTimeout != 0 && !opts.Wait {
		return nil, fmt.Errorf("client: WaitTimeout requires Wait")
	}
	if opts.WaitTimeout < 0 || opts.WaitTimeout > time.Hour {
		return nil, fmt.Errorf("client: WaitTimeout must be between zero and one hour")
	}
	q := url.Values{}
	if opts.Wait {
		q.Set("wait", "finished")
	}
	if opts.WaitTimeout > 0 {
		seconds := (opts.WaitTimeout + time.Second - 1) / time.Second
		q.Set("timeout", strconv.Itoa(int(seconds)))
	}
	if opts.IncludeOutput {
		q.Set("include_output", "true")
	}
	return q, nil
}

// StartProcess starts a tracked command (POST /v1/processes). Without Wait
// it normally returns before the command runs. A failed launch is reported
// as OutcomeStartFailed. A repeat with the same RequestID and content returns
// the original process with created false while its unique record remains on
// the target. If only the request can be read, the repeat returns an
// error and starts nothing. After removal a repeat can start new work on
// the original instance.
//
// A 409 "agent_instance_changed" refuses new work on a replacement.
// Never refresh ExpectedInstanceID to retry an uncertain submission.
// A 503 "request_index_incomplete" refuses new commands and ambiguous IDs.
// A 503 "containment_unavailable" refuses new commands without reserving an ID.
// A 503 "cleanup_unconfirmed" reserves nothing. Recheck cleanup readiness
// before submitting new work. Retained repeats still resolve.
// An earlier attempt may have executed. Reconcile it before retrying.
func (c *Client) StartProcess(ctx context.Context, request StartRequest, opts ProcessOptions) (p *Process, created bool, err error) {
	query, err := opts.query()
	if err != nil {
		return nil, false, err
	}
	var started Process
	status, err := c.doJSON(ctx, http.MethodPost, "/v1/processes", query, request, &started)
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

// MaxProcessPageLimit is the most processes the agent returns in one page,
// in the version of the API this package is written for. Processes asks for
// pages of this size, and an agent refuses a limit above its own largest.
const MaxProcessPageLimit = 1000

// ProcessPageOptions say which page of the list of processes to return.
type ProcessPageOptions struct {
	// Filter selects the processes. The zero value selects all.
	Filter ProcessFilter
	// Limit is the most processes the page may hold, from 1 to
	// MaxProcessPageLimit. Zero selects the default of at most 100.
	// The encoded size can shorten a page further.
	Limit int
	// After is a process ID: the page holds only processes accepted after
	// that one. It is the Next of an earlier page, or the ID of any
	// process, whether or not the agent still has its records. Empty
	// starts with the oldest process.
	After string
}

// ProcessPage is one page of the list of processes. The encoded page
// fits in 16 MiB unless a single process needs a page of its own, up to
// 50 MiB. Follow Next even when the page holds fewer processes than asked for.
type ProcessPage struct {
	// Processes are the processes of this page, oldest first. A page can
	// hold fewer than the limit, and none at all, without being the last:
	// only an empty Next says that.
	Processes []Process `json:"processes"`
	// Next is the value to pass as After for the following page. It is
	// empty when the list has ended.
	Next string `json:"next"`
}

// ProcessPage returns one page of the processes the agent has records of,
// oldest first (GET /v1/processes).
//
// The pages are not a picture of one moment. A process that is accepted
// while the caller goes through them comes last and is returned; one that
// is removed before the caller reaches it is not.
func (c *Client) ProcessPage(ctx context.Context, opts ProcessPageOptions) (*ProcessPage, error) {
	query := url.Values{}
	if opts.Filter.State != "" {
		query.Set("state", opts.Filter.State)
	}
	for name, value := range opts.Filter.Labels {
		query.Add("label", name+"="+value)
	}
	if opts.Limit != 0 {
		query.Set("limit", strconv.Itoa(opts.Limit))
	}
	if opts.After != "" {
		query.Set("after", opts.After)
	}
	var page ProcessPage
	if err := c.getJSON(ctx, "/v1/processes", query, &page); err != nil {
		return nil, err
	}
	return &page, nil
}

// Processes lists every process the agent has records of that the filter
// selects, oldest first. It asks for one page after the other until the
// list has ended, and holds all of them in memory: for a list that may be
// long, go through the pages with ProcessPage instead.
func (c *Client) Processes(ctx context.Context, filter ProcessFilter) ([]Process, error) {
	all := []Process{}
	opts := ProcessPageOptions{Filter: filter, Limit: MaxProcessPageLimit}
	for {
		page, err := c.ProcessPage(ctx, opts)
		if err != nil {
			return nil, err
		}
		all = append(all, page.Processes...)
		if page.Next == "" {
			return all, nil
		}
		// Positions are process IDs, and each page starts after the last.
		// An agent that sends one which does not move on would keep this
		// loop going for ever.
		if page.Next <= opts.After {
			return nil, fmt.Errorf("client: GET /v1/processes: the agent continued at %q after %q, which does not move on", page.Next, opts.After)
		}
		opts.After = page.Next
	}
}

// Process describes a process (GET /v1/processes/{id}). If a wait expires
// before completion, call Process again to continue waiting.
func (c *Client) Process(ctx context.Context, id string, opts ProcessOptions) (*Process, error) {
	query, err := opts.query()
	if err != nil {
		return nil, err
	}
	var p Process
	if err := c.getJSON(ctx, "/v1/processes/"+url.PathEscape(id), query, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// StopProcess asks the agent to stop the process
// (POST /v1/processes/{id}/stop) and returns the process as it is then. It
// does not wait for the process to end: call Process with Wait for that.
//
// When the runner handles the stop, the outcome is OutcomeStopped even
// if the command exits voluntarily. The runner escalates to force if
// the tree remains after the grace period. A late request
// during leftover cleanup preserves OutcomeExited and the original grace
// period. Check the outcome and cleanup separately from Stop.Forced.
// The call is safe to repeat. If the process had already finished,
// requested is false and the recorded outcome stands.
func (c *Client) StopProcess(ctx context.Context, id string) (p *Process, requested bool, err error) {
	var stopped Process
	status, err := c.doJSON(ctx, http.MethodPost, "/v1/processes/"+url.PathEscape(id)+"/stop", nil, nil, &stopped)
	if err != nil {
		return nil, false, err
	}
	return &stopped, status == http.StatusAccepted, nil
}

// DeleteProcess removes the records and the captured output of a finished
// process (DELETE /v1/processes/{id}). The process is unknown afterwards,
// and its RequestID can be used for a new process.
//
// A process that has not finished is refused with the code
// "process_not_finished". Records protected during incomplete recovery
// return "process_record_unresolved" even if unreadable. A finished process
// returns 409 "cleanup_unconfirmed" if the agent cannot establish that
// its Linux cgroup work has ended or been intentionally released.
func (c *Client) DeleteProcess(ctx context.Context, id string) error {
	_, err := c.doJSON(ctx, http.MethodDelete, "/v1/processes/"+url.PathEscape(id), nil, nil, nil)
	return err
}
