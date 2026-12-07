package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/bhilton/remote-agent/internal/process"
)

// maxStartBody bounds a start request. A script is sent whole in the body
// and can be long, but not without end: the agent holds the body in memory.
const maxStartBody = 16 << 20

// startBody is the body of POST /v1/processes.
type startBody struct {
	RequestID *string           `json:"request_id"`
	Argv      []string          `json:"argv"`
	Script    *string           `json:"script"`
	Cwd       *string           `json:"cwd"`
	Env       map[string]string `json:"env"`
	Capture   *captureBody      `json:"capture"`
	Labels    map[string]string `json:"labels"`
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

func bodyError(err error) error {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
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
	for _, field := range []struct {
		name   string
		given  *string
		target *string
	}{
		{"request_id", b.RequestID, &request.RequestID},
		{"script", b.Script, &request.Script},
		{"cwd", b.Cwd, &request.Cwd},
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
	return request, nil
}

// processBody is a process as the API reports it.
type processBody struct {
	ID         string            `json:"id"`
	RequestID  string            `json:"request_id,omitempty"`
	State      string            `json:"state"`
	Outcome    string            `json:"outcome,omitempty"`
	ExitCode   *int64            `json:"exit_code,omitempty"`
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
}

type outputBody struct {
	Size int64 `json:"size"`
}

// processListBody is the body of GET /v1/processes.
type processListBody struct {
	Processes []processBody `json:"processes"`
}

func processBodyOf(p *process.Process) processBody {
	body := processBody{
		ID:         p.ID,
		RequestID:  p.RequestID,
		State:      p.State,
		Outcome:    p.Outcome,
		ExitCode:   p.ExitCode,
		Detail:     p.Detail,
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

func outputBodyOf(output *process.Output) *outputBody {
	if output == nil {
		return nil
	}
	return &outputBody{Size: output.Size}
}
