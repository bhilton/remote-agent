// Package server implements the agent's HTTP API under /v1 (ADR 0012).
//
// Every response body is JSON. An error is the HTTP status plus
// {"error": {"code": "...", "message": "..."}}. The API is described in
// api/openapi.yaml, and the acceptance suite checks responses against it.
package server

import (
	"net/http"
	"path"
	"sort"
	"strings"
)

// NewHandler returns the handler for the whole API.
func NewHandler(info AgentInfo) http.Handler {
	mux := http.NewServeMux()
	handle(mux, "/v1/agent", methods{http.MethodGet: agentHandler(info)})
	mux.HandleFunc("/", notFound)
	return exactPaths(mux)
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
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed",
			r.Method+" is not supported on "+endpoint)
	})
}

func notFound(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusNotFound, "not_found", "no such endpoint: "+r.URL.Path)
}
