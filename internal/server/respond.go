package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/bhilton/remote-agent/internal/process"
	"github.com/bhilton/remote-agent/internal/tracker"
)

// Error codes. A code is part of the contract: clients test for it, and
// codes are only ever added (docs/api.md).
const (
	codeNotFound          = "not_found"
	codeMethodNotAllowed  = "method_not_allowed"
	codeInternal          = "internal"
	codeInvalidRequest    = "invalid_request"
	codeRequestTooLarge   = "request_too_large"
	codeRequestIDReused   = "request_id_reused"
	codeProcessNotFound   = "process_not_found"
	codeOutputNotCaptured = "output_not_captured"
	codeOffsetOutOfRange  = "offset_out_of_range"
	codeNotFinished       = "process_not_finished"
	codeFileNotFound      = "file_not_found"
	codePermissionDenied  = "permission_denied"
	codeNotAFile          = "not_a_file"
	codeNotADirectory     = "not_a_directory"
	codeDirectoryNotEmpty = "directory_not_empty"
	codeFileInUse         = "file_in_use"
	codeChecksumMismatch  = "checksum_mismatch"
	codeInvalidCursor     = "invalid_cursor"
	codeRequestTimeout    = "request_timeout"

	codeOriginNotAllowed     = "origin_not_allowed"
	codeHostNotAllowed       = "host_not_allowed"
	codeUnsupportedMediaType = "unsupported_media_type"
)

// errorBody is the body of every error response.
type errorBody struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	// Code is a stable identifier that clients can test for.
	Code string `json:"code"`
	// Message is for people. Its wording is not part of the contract.
	Message string `json:"message"`
}

// writeJSON sends value as the JSON body of a response with the given status.
func writeJSON(w http.ResponseWriter, status int, value any) {
	body, err := json.Marshal(value)
	if err != nil {
		// Every value passed here is one of the server's own response
		// types, so this is a programming error. It is still answered in
		// the documented format.
		status = http.StatusInternalServerError
		body = []byte(`{"error":{"code":"internal","message":"the response could not be encoded"}}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(append(body, '\n'))
}

// writeError sends an error response in the documented format.
func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, errorBody{Error: errorDetail{Code: code, Message: message}})
}

// apiError is an error that already knows how it is answered.
type apiError struct {
	status  int
	code    string
	message string
}

func (e *apiError) Error() string {
	return e.message
}

// invalidRequest returns the error for a request that the client must
// change before it can succeed.
func invalidRequest(format string, args ...any) *apiError {
	return &apiError{status: http.StatusBadRequest, code: codeInvalidRequest, message: fmt.Sprintf(format, args...)}
}

// internalMessage is all that a client is told about a failure of the
// agent's own. The error itself names files of the agent, with their full
// paths inside the state location, and its wording is whatever a library
// chose. Neither is for a client to read or to depend on; the error is in
// the agent's log.
const internalMessage = "the agent failed to carry out the request; the reason is in the agent's log"

// fail answers a request with the response that belongs to err. An error it
// does not know is the agent's own failure: it is logged, and answered with
// status 500 and no more than internalMessage.
func (a *api) fail(w http.ResponseWriter, err error) {
	if answerKnown(w, err) {
		return
	}
	a.log.Error("request failed", "error", err.Error())
	writeError(w, http.StatusInternalServerError, codeInternal, internalMessage)
}

// answerKnown writes the response for an error that says how it is answered
// and reports whether err was one.
func answerKnown(w http.ResponseWriter, err error) bool {
	var known *apiError
	var invalid *process.InvalidError
	switch {
	case errors.As(err, &known):
		writeError(w, known.status, known.code, known.message)
	case stalled(err):
		// The rest of the body may still arrive at any time, and it could
		// not be told from a new request: the connection cannot be used
		// again (ADR 0035).
		w.Header().Set("Connection", "close")
		writeError(w, http.StatusRequestTimeout, codeRequestTimeout, err.Error())
	case errors.As(err, &invalid):
		writeError(w, http.StatusBadRequest, codeInvalidRequest, invalid.Error())
	case errors.Is(err, process.ErrNotFound):
		writeError(w, http.StatusNotFound, codeProcessNotFound, "there is no process with this ID")
	case errors.Is(err, tracker.ErrNotCaptured):
		writeError(w, http.StatusNotFound, codeOutputNotCaptured, "this stream of the process is not captured in a file of its own")
	case errors.Is(err, tracker.ErrNotFinished):
		writeError(w, http.StatusConflict, codeNotFinished, "the process has not finished; stop it first")
	case errors.Is(err, tracker.ErrRequestIDReused):
		writeError(w, http.StatusConflict, codeRequestIDReused, "the request_id was already used for a different request")
	default:
		return false
	}
	return true
}
