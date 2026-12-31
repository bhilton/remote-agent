package process

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
)

// Where a standard stream of a process goes.
const (
	// CaptureFile records the stream in a file in the process directory.
	CaptureFile = "file"
	// CaptureDiscard throws the stream away.
	CaptureDiscard = "discard"
	// CaptureStdout sends stderr wherever stdout goes, so that both are in
	// one file in the order they were written. It is valid for stderr only.
	CaptureStdout = "stdout"
)

// maxRequestIDLength bounds a request ID. A UUID has 36 characters.
const maxRequestIDLength = 128

// Capture says where stdout and stderr of a process go.
type Capture struct {
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`
}

// Request is what a client asks for when it starts a process. The command is
// either Argv, run directly, or Script, shell text that is run through the
// platform's shell by way of a script file (ADR 0017).
type Request struct {
	// RequestID makes the request safe to repeat. It may be empty.
	RequestID string `json:"request_id"`
	// Argv is the program and its arguments.
	Argv []string `json:"argv"`
	// Script is shell text. It is never parsed.
	Script string `json:"script"`
	// Cwd is the working directory, an absolute path. Empty means the
	// working directory of the agent.
	Cwd string `json:"cwd"`
	// Env is added to the agent's environment, replacing variables of the
	// same name.
	Env map[string]string `json:"env"`
	// Capture says where stdout and stderr go.
	Capture Capture `json:"capture"`
	// Labels are stored and returned unchanged, for the client's own use.
	Labels map[string]string `json:"labels"`

	// The fields below were added after the first records were written. Each
	// is left out of the fingerprint while it has its default, so that a
	// request that does not use it has the fingerprint it always had, and a
	// client may repeat such a request across an update of the agent.

	// TimeoutSeconds is how long the command may run before it is stopped.
	// Zero means no deadline.
	TimeoutSeconds int64 `json:"timeout_seconds,omitempty"`
	// GraceSeconds is how long the process gets to end after a graceful stop
	// request before the runner escalates. Nil means DefaultGraceSeconds.
	// Zero skips the graceful request.
	GraceSeconds *int64 `json:"grace_seconds,omitempty"`
	// LeftoverChildren is LeftoverKeep, or empty for the default,
	// LeftoverStop.
	LeftoverChildren string `json:"leftover_children,omitempty"`
	// ExpectedInstanceID binds new execution to the inspected agent.
	// Historical requests omit it, including in their fingerprints.
	ExpectedInstanceID string `json:"expected_instance_id,omitempty"`
}

// Limits for the times in a request. They keep a duration in seconds well
// inside what the runner's timers can hold.
const (
	// MaxTimeoutSeconds is ten years.
	MaxTimeoutSeconds = 10 * 365 * 24 * 3600
	// MaxGraceSeconds is one day.
	MaxGraceSeconds = 24 * 3600
)

// InvalidError says what is wrong with a request.
type InvalidError struct {
	// Field is the name of the field as the client sent it.
	Field string
	// Problem completes the sentence that starts with the field name.
	Problem string
}

// Error implements the error interface.
func (e *InvalidError) Error() string {
	return e.Field + ": " + e.Problem
}

func invalid(field, format string, args ...any) error {
	return &InvalidError{Field: field, Problem: fmt.Sprintf(format, args...)}
}

// Normalize fills in the defaults and reports the first thing that is wrong
// with the request, as an *InvalidError.
func (r *Request) Normalize() error {
	if r.Capture.Stdout == "" {
		r.Capture.Stdout = CaptureFile
	}
	if r.Capture.Stderr == "" {
		r.Capture.Stderr = CaptureFile
	}
	checks := []func() error{
		r.checkRequestID, r.checkCommand, r.checkCwd, r.checkEnv, r.checkProgramLookup, r.checkCapture,
		r.checkLabels, r.checkTimes, r.checkLeftoverChildren,
	}
	for _, check := range checks {
		if err := check(); err != nil {
			return err
		}
	}
	return nil
}

func (r *Request) checkRequestID() error {
	if len(r.RequestID) > maxRequestIDLength {
		return invalid("request_id", "must not be longer than %d bytes", maxRequestIDLength)
	}
	return nil
}

func (r *Request) checkCommand() error {
	switch {
	case len(r.Argv) > 0 && r.Script != "":
		return invalid("argv", "must not be given together with script")
	case len(r.Argv) == 0 && r.Script == "":
		return invalid("argv", "or script must be given, and must not be empty")
	case r.Script != "":
		return checkNoNUL("script", r.Script)
	case r.Argv[0] == "":
		return invalid("argv", "must start with the program to run")
	}
	for _, argument := range r.Argv {
		if err := checkNoNUL("argv", argument); err != nil {
			return err
		}
	}
	return nil
}

func (r *Request) checkCwd() error {
	if r.Cwd != "" && !filepath.IsAbs(r.Cwd) {
		return invalid("cwd", "must be an absolute path")
	}
	return checkNoNUL("cwd", r.Cwd)
}

func (r *Request) checkEnv() error {
	for name, value := range r.Env {
		if name == "" || strings.ContainsAny(name, "=\x00") {
			return invalid("env", "the variable name %q must not be empty or contain \"=\"", name)
		}
		if err := checkNoNUL("env", value); err != nil {
			return err
		}
	}
	return nil
}

func (r *Request) checkCapture() error {
	if r.Capture.Stdout != CaptureFile && r.Capture.Stdout != CaptureDiscard {
		return invalid("capture.stdout", "must be %q or %q", CaptureFile, CaptureDiscard)
	}
	switch r.Capture.Stderr {
	case CaptureFile, CaptureDiscard, CaptureStdout:
		return nil
	}
	return invalid("capture.stderr", "must be %q, %q or %q", CaptureFile, CaptureDiscard, CaptureStdout)
}

// checkLabels refuses a label name with "=" in it, because a list is
// filtered with "name=value".
func (r *Request) checkLabels() error {
	for name := range r.Labels {
		if name == "" || strings.Contains(name, "=") {
			return invalid("labels", "the label name %q must not be empty or contain \"=\"", name)
		}
	}
	return nil
}

func (r *Request) checkTimes() error {
	if r.TimeoutSeconds < 0 || r.TimeoutSeconds > MaxTimeoutSeconds {
		return invalid("timeout_seconds", "must be from 1 to %d", int64(MaxTimeoutSeconds))
	}
	if r.GraceSeconds == nil {
		return nil
	}
	if *r.GraceSeconds < 0 || *r.GraceSeconds > MaxGraceSeconds {
		return invalid("grace_seconds", "must be from 0 to %d", int64(MaxGraceSeconds))
	}
	// A default that was spelled out is the same request as one that left
	// it out, and must have the same fingerprint.
	if *r.GraceSeconds == DefaultGraceSeconds {
		r.GraceSeconds = nil
	}
	return nil
}

func (r *Request) checkLeftoverChildren() error {
	switch r.LeftoverChildren {
	case "", LeftoverKeep:
		return nil
	case LeftoverStop:
		// The default, spelled out.
		r.LeftoverChildren = ""
		return nil
	}
	return invalid("leftover_children", "must be %q or %q", LeftoverStop, LeftoverKeep)
}

// checkNoNUL refuses a zero byte, which no operating system can pass to a
// process: the text would be cut off there.
func checkNoNUL(field, value string) error {
	if strings.ContainsRune(value, 0) {
		return invalid(field, "must not contain a zero byte")
	}
	return nil
}

// Fingerprint identifies the content of a normalized request. Two requests
// with the same request ID are the same request only when their fingerprints
// match.
func (r *Request) Fingerprint() string {
	// The encoding is the same for equal requests: struct fields are
	// written in their declared order and map keys are sorted. A fingerprint
	// is stored in the request record, so the encoding of a request must
	// never change; see the note on the fields that were added later.
	encoded, err := json.Marshal(r)
	if err != nil {
		// A Request holds only strings and numbers, so it can always be
		// encoded.
		panic(err)
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}
