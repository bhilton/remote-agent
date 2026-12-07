package server

import (
	"encoding/json"
	"net/http"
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
