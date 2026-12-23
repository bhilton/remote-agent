package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/bhilton/remote-agent/internal/process"
	"github.com/bhilton/remote-agent/internal/tracker"
)

// maxStartBody bounds a start request. A script is sent whole in the body
// and can be long, but not without end: the agent holds the body in memory.
const maxStartBody = 16 << 20

// maxEmptyBody bounds the body of a request that takes no parameters.
const maxEmptyBody = 1 << 10

// startBody is the body of POST /v1/processes.
type startBody struct {
	ExpectedInstanceID json.RawMessage   `json:"expected_instance_id"`
	RequestID          *string           `json:"request_id"`
	Argv               []string          `json:"argv"`
	Script             *string           `json:"script"`
	Cwd                *string           `json:"cwd"`
	Env                map[string]string `json:"env"`
	Capture            *captureBody      `json:"capture"`
	Labels             map[string]string `json:"labels"`
	TimeoutSeconds     *int64            `json:"timeout_seconds"`
	GraceSeconds       *int64            `json:"grace_seconds"`
	LeftoverChildren   *string           `json:"leftover_children"`
}

type captureBody struct {
	Stdout string `json:"stdout,omitempty"`
	Stderr string `json:"stderr,omitempty"`
}

// decodeStart reads the body of a start request.
//
// A field the agent does not know is refused. Fields that later versions
// add, such as a deadline, change what the process does, and an agent that
// ignored one would run the process without it and say nothing.
func decodeStart(w http.ResponseWriter, r *http.Request) (*process.Request, error) {
	if err := requireJSON(r); err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxStartBody))
	decoder.DisallowUnknownFields()
	var body startBody
	if err := decoder.Decode(&body); err != nil {
		return nil, bodyError(err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, invalidRequest("the body must be one JSON object and nothing more")
	}
	return body.request()
}

// decodeNoParameters reads the body of a request that takes no parameters.
// The body may be left out or be an empty JSON object. Anything else is
// refused, so that a field a later version adds is not dropped without a
// word. A body that is sent must be declared as JSON; a request without one
// needs no Content-Type.
func decodeNoParameters(w http.ResponseWriter, r *http.Request) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxEmptyBody))
	decoder.DisallowUnknownFields()
	var body struct{}
	err := decoder.Decode(&body)
	if errors.Is(err, io.EOF) {
		return nil
	}
	if typeErr := requireJSON(r); typeErr != nil {
		return typeErr
	}
	if err != nil {
		return invalidRequest("the body must be left out or be an empty JSON object: %v", err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return invalidRequest("the body must be one JSON object and nothing more")
	}
	return nil
}

// bodyError returns the error for a body that could not be decoded.
func bodyError(err error) error {
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return &apiError{
			status:  http.StatusRequestEntityTooLarge,
			code:    codeRequestTooLarge,
			message: "the request body is larger than the limit of 16 MiB",
		}
	}
	return invalidRequest("the body is not a valid start request: %v", err)
}

// request turns the body into a request. Whether the values make sense is
// checked where the request is used.
func (b *startBody) request() (*process.Request, error) {
	request := &process.Request{Argv: b.Argv, Env: b.Env, Labels: b.Labels}
	// Only omission permits historical replay. A *string would also
	// decode an explicit null as an absent field.
	if b.ExpectedInstanceID != nil {
		if err := json.Unmarshal(b.ExpectedInstanceID, &request.ExpectedInstanceID); err != nil || request.ExpectedInstanceID == "" {
			return nil, invalidRequest("expected_instance_id: must be a nonempty string")
		}
	}
	for _, field := range []struct {
		name   string
		given  *string
		target *string
	}{
		{"request_id", b.RequestID, &request.RequestID},
		{"script", b.Script, &request.Script},
		{"cwd", b.Cwd, &request.Cwd},
		{"leftover_children", b.LeftoverChildren, &request.LeftoverChildren},
	} {
		if field.given == nil {
			continue
		}
		// An empty value is the same as none everywhere past this point, so
		// one that was sent on purpose is refused here.
		if *field.given == "" {
			return nil, invalidRequest("%s: must not be empty", field.name)
		}
		*field.target = *field.given
	}
	if b.Capture != nil {
		request.Capture = process.Capture{Stdout: b.Capture.Stdout, Stderr: b.Capture.Stderr}
	}
	if b.TimeoutSeconds != nil {
		// Zero means "no deadline" everywhere past this point. A client that
		// sends it has more likely made a mistake than asked for that.
		if *b.TimeoutSeconds < 1 {
			return nil, invalidRequest("timeout_seconds: must be at least 1; leave it out for a process without a deadline")
		}
		request.TimeoutSeconds = *b.TimeoutSeconds
	}
	request.GraceSeconds = b.GraceSeconds
	return request, nil
}

// processBody is a process as the API reports it.
type processBody struct {
	ID         string            `json:"id"`
	RequestID  string            `json:"request_id,omitempty"`
	State      string            `json:"state"`
	Outcome    string            `json:"outcome,omitempty"`
	ExitCode   *int64            `json:"exit_code,omitempty"`
	Cleanup    string            `json:"cleanup,omitempty"`
	Detail     string            `json:"detail,omitempty"`
	AcceptedAt time.Time         `json:"accepted_at"`
	StartedAt  *time.Time        `json:"started_at,omitempty"`
	FinishedAt *time.Time        `json:"finished_at,omitempty"`
	PID        int               `json:"pid,omitempty"`
	Argv       []string          `json:"argv,omitempty"`
	ScriptFile string            `json:"script_file,omitempty"`
	Cwd        string            `json:"cwd,omitempty"`
	Capture    captureBody       `json:"capture"`
	Labels     map[string]string `json:"labels"`
	Stdout     *outputBody       `json:"stdout,omitempty"`
	Stderr     *outputBody       `json:"stderr,omitempty"`
	// TimeoutSeconds is left out for a process without a deadline.
	TimeoutSeconds   int64  `json:"timeout_seconds,omitempty"`
	GraceSeconds     int64  `json:"grace_seconds"`
	LeftoverChildren string `json:"leftover_children"`
	// Stop is left out while nobody has asked for a stop and the deadline
	// has not passed.
	Stop                    *stopBody `json:"stop,omitempty"`
	LeftoverChildrenStopped int       `json:"leftover_children_stopped"`
	InterruptReason         string    `json:"interrupt_reason,omitempty"`
}

// stopBody describes the stop of a process.
type stopBody struct {
	Reason      string    `json:"reason"`
	RequestedAt time.Time `json:"requested_at"`
	Forced      bool      `json:"forced"`
}

type outputBody struct {
	Size int64  `json:"size"`
	Data []byte `json:"data,omitzero"`
	More *bool  `json:"more,omitempty"`
}

func (a *api) processBodyOf(p *process.Process) processBody {
	body := processBody{
		ID:         p.ID,
		RequestID:  p.RequestID,
		State:      p.State,
		Outcome:    p.Outcome,
		Cleanup:    a.processes.Cleanup(p),
		ExitCode:   p.ExitCode,
		Detail:     responseDetail(p.Detail),
		AcceptedAt: p.AcceptedAt,
		StartedAt:  timeOrNil(p.StartedAt),
		FinishedAt: timeOrNil(p.FinishedAt),
		PID:        p.PID,
		Argv:       p.Argv,
		ScriptFile: p.ScriptFile,
		Cwd:        p.Cwd,
		Capture:    captureBody{Stdout: p.Capture.Stdout, Stderr: p.Capture.Stderr},
		Labels:     p.Labels,
		Stdout:     outputBodyOf(p.Stdout),
		Stderr:     outputBodyOf(p.Stderr),

		TimeoutSeconds:          p.TimeoutSeconds,
		GraceSeconds:            p.GraceSeconds,
		LeftoverChildren:        p.LeftoverChildren,
		Stop:                    stopBodyOf(p.Stop),
		LeftoverChildrenStopped: p.LeftoverStopped,
		InterruptReason:         p.InterruptReason,
	}
	if body.Labels == nil {
		// Always an object, so that a client can read a label without first
		// checking that there are any.
		body.Labels = map[string]string{}
	}
	return body
}

func timeOrNil(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func stopBodyOf(stop *process.Stop) *stopBody {
	if stop == nil {
		return nil
	}
	return &stopBody{Reason: stop.Reason, RequestedAt: stop.RequestedAt, Forced: stop.Forced}
}

func outputBodyOf(output *process.Output) *outputBody {
	if output == nil {
		return nil
	}
	return &outputBody{Size: output.Size}
}

func (a *api) writeProcess(w http.ResponseWriter, status int, p *process.Process, includeOutput bool) {
	body := a.processBodyOf(p)
	if includeOutput {
		if err := body.Stdout.include(p.Stdout); err != nil {
			a.fail(w, err)
			return
		}
		if err := body.Stderr.include(p.Stderr); err != nil {
			a.fail(w, err)
			return
		}
	}
	var data bytes.Buffer
	if err := encodeProcess(&data, body); err != nil {
		a.fail(w, err)
		return
	}
	a.sendProcessJSON(w, status, data.Bytes())
}

func (body *outputBody) include(output *process.Output) error {
	if output == nil {
		return nil
	}
	data, size, err := tracker.ReadPrefix(output, 64<<10)
	if err != nil {
		return err
	}
	more := size > int64(len(data))
	body.Size, body.Data, body.More = size, data, &more
	return nil
}
