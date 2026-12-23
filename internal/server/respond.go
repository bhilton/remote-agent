package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/bhilton/remote-agent/internal/process"
	"github.com/bhilton/remote-agent/internal/state"
	"github.com/bhilton/remote-agent/internal/tracker"
)

// Error codes. A code is part of the contract: clients test for it, and
// codes are only ever added (docs/api.md).
const (
	codeNotFound                = "not_found"
	codeMethodNotAllowed        = "method_not_allowed"
	codeInternal                = "internal"
	codeDiskFull                = "disk_full"
	codeInvalidRequest          = "invalid_request"
	codeRequestTooLarge         = "request_too_large"
	codeAgentInstanceChanged    = "agent_instance_changed"
	codeContainmentUnavailable  = "containment_unavailable"
	codeRequestIndexIncomplete  = "request_index_incomplete"
	codeProcessRecordUnresolved = "process_record_unresolved"
	codeRequestIDReused         = "request_id_reused"
	codeProcessNotFound         = "process_not_found"
	codeOutputNotCaptured       = "output_not_captured"
	codeOffsetOutOfRange        = "offset_out_of_range"
	codeCleanupUnconfirmed      = "cleanup_unconfirmed"
	codeNotFinished             = "process_not_finished"
	codeFileNotFound            = "file_not_found"
	codePermissionDenied        = "permission_denied"
	codeNotAFile                = "not_a_file"
	codeNotADirectory           = "not_a_directory"
	codeAlreadyExists           = "already_exists"
	codeDirectoryNotEmpty       = "directory_not_empty"
	codeFileInUse               = "file_in_use"
	codeInvalidCursor           = "invalid_cursor"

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

// fail returns the reason for a server error even when a full disk
// keeps the log from recording it (ADR 0012).
func (a *api) fail(w http.ResponseWriter, err error) {
	var known *apiError
	var invalid *process.InvalidError
	switch {
	case errors.As(err, &known):
		writeError(w, known.status, known.code, known.message)
	case errors.As(err, &invalid):
		writeError(w, http.StatusBadRequest, codeInvalidRequest, invalid.Error())
	case errors.Is(err, process.ErrNotFound):
		writeError(w, http.StatusNotFound, codeProcessNotFound, "there is no process with this ID")
	case errors.Is(err, tracker.ErrNotCaptured):
		writeError(w, http.StatusNotFound, codeOutputNotCaptured, "this stream of the process is not captured in a file of its own")
	case errors.Is(err, tracker.ErrCleanupBlocked):
		writeError(w, http.StatusServiceUnavailable, codeCleanupUnconfirmed, "New commands are disabled until process cleanup is confirmed.")
	case errors.Is(err, tracker.ErrCleanupUnconfirmed):
		writeError(w, http.StatusConflict, codeCleanupUnconfirmed, "Cannot remove the process until cgroup cleanup or release is confirmed.")
	case errors.Is(err, tracker.ErrNotFinished):
		writeError(w, http.StatusConflict, codeNotFinished, "the process has not finished; stop it first")
	case errors.Is(err, tracker.ErrRequestIndexIncomplete):
		writeError(w, http.StatusServiceUnavailable, codeRequestIndexIncomplete, "Request recovery is incomplete. Reconcile earlier attempts, repair the records and restart the agent.")
	case errors.Is(err, tracker.ErrAgentInstanceChanged):
		writeError(w, http.StatusConflict, codeAgentInstanceChanged, "The serving instance differs from expected_instance_id. An earlier attempt may have executed.")
	case errors.Is(err, tracker.ErrContainmentUnavailable):
		writeError(w, http.StatusServiceUnavailable, codeContainmentUnavailable, "Process containment is unavailable. Repair the installation, restart the agent and reconcile earlier attempts before authorizing new work.")
	case errors.Is(err, tracker.ErrProcessRecordUnresolved):
		writeError(w, http.StatusConflict, codeProcessRecordUnresolved, "Startup could not establish a unique request identity for this process.")
	case errors.Is(err, tracker.ErrRequestIDReused):
		writeError(w, http.StatusConflict, codeRequestIDReused, "the request_id was already used for a different request")
	default:
		message := err.Error()
		a.log.Error("request failed", "error", message)
		code := codeInternal
		if state.DiskFull(err) {
			code = codeDiskFull
		}
		writeError(w, http.StatusInternalServerError, code, message)
	}
}
