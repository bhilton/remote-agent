// Package server implements the agent's HTTP API under /v1 (ADR 0012).
//
// Control responses are JSON; captured output and file content are plain
// byte streams, and followed files come as a stream of events. An
// error is the HTTP status plus {"error": {"code": "...", "message": "..."}}.
// The API is described in api/openapi.yaml, and the acceptance suite checks
// responses against it.
package server

import (
	"log/slog"
	"net/http"
	"path"
	"sort"
	"strings"

	"github.com/bhilton/remote-agent/internal/tracker"
)

// api holds what the handlers work with.
type api struct {
	info      AgentInfo
	processes *tracker.Tracker
	log       *slog.Logger
}

// NewHandler returns the handler for the whole API. Failures that are the
// agent's own are written to log, and so are requests refused because they
// come from a web page.
func NewHandler(info AgentInfo, processes *tracker.Tracker, log *slog.Logger) http.Handler {
	a := &api{info: info, processes: processes, log: log}
	mux := http.NewServeMux()
	handle(mux, "/v1/agent", methods{http.MethodGet: a.getAgent})
	handle(mux, "/v1/processes", methods{http.MethodGet: a.listProcesses, http.MethodPost: a.startProcess})
	handle(mux, "/v1/processes/{id}", methods{http.MethodGet: a.getProcess, http.MethodDelete: a.deleteProcess})
	handle(mux, "/v1/processes/{id}/stop", methods{http.MethodPost: a.stopProcess})
	handle(mux, "/v1/processes/{id}/stdout", methods{http.MethodGet: a.getOutput(tracker.Stdout)})
	handle(mux, "/v1/processes/{id}/stderr", methods{http.MethodGet: a.getOutput(tracker.Stderr)})
	handle(mux, "/v1/files", methods{http.MethodDelete: a.deleteFile})
	handle(mux, "/v1/files/content", methods{http.MethodGet: a.getFileContent, http.MethodPut: a.putFileContent})
	handle(mux, "/v1/files/stat", methods{http.MethodGet: a.statFile})
	handle(mux, "/v1/files/space", methods{http.MethodGet: a.filesystemSpace})
	handle(mux, "/v1/files/list", methods{http.MethodGet: a.listFiles})
	handle(mux, "/v1/files/checksum", methods{http.MethodGet: a.checksumFile})
	handle(mux, "/v1/files/archive", methods{http.MethodGet: a.archiveFiles})
	handle(mux, "/v1/files/mkdir", methods{http.MethodPost: a.makeDirectory})
	handle(mux, "/v1/follow", methods{http.MethodGet: a.followFiles})
	mux.HandleFunc("/", notFound)
	return refuseOrigin(exactPaths(mux), log)
}

// exactPaths answers "not found" for a path that is not in its plain form,
// such as "/v1//agent" or "/v1/./agent".
//
// ServeMux would redirect such a request to the cleaned path, with an HTML
// body. A client that sends one has built the path wrongly, and following a
// redirect would hide that.
func exactPaths(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if path.Clean(r.URL.Path) != r.URL.Path {
			notFound(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// methods maps HTTP methods to the handlers of one path.
type methods map[string]http.HandlerFunc

// handle registers the handlers of one path.
//
// It also registers the path without a method, which catches every other
// method. Without that, ServeMux would answer a wrong method itself, in plain
// text, and with the catch-all pattern registered it would report the path as
// not found. Clients are promised the JSON error format on every response.
func handle(mux *http.ServeMux, endpoint string, handlers methods) {
	allowed := make([]string, 0, len(handlers))
	for method, handler := range handlers {
		mux.HandleFunc(method+" "+endpoint, handler)
		allowed = append(allowed, method)
	}
	sort.Strings(allowed)
	allow := strings.Join(allowed, ", ")
	mux.HandleFunc(endpoint, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Allow", allow)
		writeError(w, http.StatusMethodNotAllowed, codeMethodNotAllowed,
			r.Method+" is not supported on "+r.URL.Path)
	})
}

func notFound(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusNotFound, codeNotFound, "no such endpoint: "+r.URL.Path)
}
