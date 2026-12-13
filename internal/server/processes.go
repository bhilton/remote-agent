package server

import (
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/bhilton/remote-agent/internal/process"
	"github.com/bhilton/remote-agent/internal/tracker"
)

const (
	// defaultWaitSeconds is how long a waiting request stays open when the
	// client names no timeout.
	defaultWaitSeconds = 60
	// maxWaitSeconds bounds the timeout a client may ask for. A wait is
	// meant to be repeated; an answer at least once an hour also tells the
	// client that the agent is still reachable (ADR 0016).
	maxWaitSeconds = 3600
	// defaultListLimit is how many processes a page of the list holds at
	// most when the client names no limit, and maxListLimit the largest
	// limit a client may name (ADR 0039). There is no value for "all": a
	// client that does not follow the pages must not be handed everything
	// the machine has run.
	defaultListLimit = 100
	maxListLimit     = 1000
)

// startProcess is POST /v1/processes. The status is 201 when the request
// started a process and 200 when it repeated an earlier one.
func (a *api) startProcess(w http.ResponseWriter, r *http.Request) {
	opts, err := processOptionsOf(r)
	if err != nil {
		a.fail(w, err)
		return
	}
	request, err := decodeStart(w, r)
	if err != nil {
		a.fail(w, err)
		return
	}
	p, created, err := a.processes.Start(request)
	if err != nil {
		a.fail(w, err)
		return
	}
	if opts.wait && !p.Finished() {
		p, err = a.processes.Wait(r.Context(), p.ID, opts.timeout)
		if err != nil {
			a.fail(w, err)
			return
		}
	}
	a.writeProcess(w, createdOrOK(created), p, opts.includeOutput)
}

type processOptions struct {
	wait          bool
	timeout       time.Duration
	includeOutput bool
}

// Validate the response options before a start can consume a request ID.
func processOptionsOf(r *http.Request) (processOptions, error) {
	query, err := queryOf(r, "wait", "timeout", "include_output")
	if err != nil {
		return processOptions{}, err
	}
	wait, timeout, err := waitOf(query)
	if err != nil {
		return processOptions{}, err
	}
	// booleanParameter treats an empty value as false. An explicit but
	// malformed option must not allow a command to start.
	if query.Has("include_output") && query.Get("include_output") == "" {
		return processOptions{}, invalidRequest("include_output must be true or false")
	}
	include, err := booleanParameter(query, "include_output")
	return processOptions{wait: wait, timeout: timeout, includeOutput: include}, err
}

// listProcesses is GET /v1/processes. It answers one page of the list
// (ADR 0039).
func (a *api) listProcesses(w http.ResponseWriter, r *http.Request) {
	query, err := queryOf(r, "state", "label", "limit", "after")
	if err != nil {
		a.fail(w, err)
		return
	}
	filter, err := filterOf(query)
	if err != nil {
		a.fail(w, err)
		return
	}
	after, limit, err := positionOf(query)
	if err != nil {
		a.fail(w, err)
		return
	}
	page, err := a.processes.List(filter, after, limit)
	if err != nil {
		a.fail(w, err)
		return
	}
	body := processListBody{Processes: make([]processBody, 0, len(page.Processes)), Next: page.Next}
	for _, p := range page.Processes {
		body.Processes = append(body.Processes, processBodyOf(p))
	}
	writeJSON(w, http.StatusOK, body)
}

// filterOf reads the filter of a list request: "state" once, and "label" as
// "name=value" any number of times.
func filterOf(query url.Values) (tracker.Filter, error) {
	filter := tracker.Filter{Labels: map[string]string{}}
	var err error
	if filter.State, _, err = single(query, "state"); err != nil {
		return tracker.Filter{}, err
	}
	switch filter.State {
	case "", process.StateAccepted, process.StateRunning, process.StateFinished:
	default:
		return tracker.Filter{}, invalidRequest("state: %q must be %q, %q or %q",
			filter.State, process.StateAccepted, process.StateRunning, process.StateFinished)
	}
	for _, label := range query["label"] {
		name, value, found := strings.Cut(label, "=")
		if !found || name == "" {
			return tracker.Filter{}, invalidRequest("label: %q must have the form name=value", label)
		}
		filter.Labels[name] = value
	}
	return filter, nil
}

// positionOf reads where a page of the list starts and how long it may be:
// "after" and "limit", each at most once.
func positionOf(query url.Values) (after string, limit int, err error) {
	after, given, err := single(query, "after")
	if err != nil {
		return "", 0, err
	}
	// An ID that names no process is still a position, but anything that
	// is not of the form of an ID is a mistake of the client.
	if given && !process.ValidID(after) {
		return "", 0, invalidRequest("after: %q is not a process ID", after)
	}
	n, err := integerParameter(query, "limit", defaultListLimit, 1, maxListLimit)
	if err != nil {
		return "", 0, err
	}
	return after, int(n), nil
}

// getProcess is GET /v1/processes/{id}. With wait=finished the request stays
// open until the process has finished or the timeout has passed, and the
// answer is the process as it is then (ADR 0016).
func (a *api) getProcess(w http.ResponseWriter, r *http.Request) {
	opts, err := processOptionsOf(r)
	if err != nil {
		a.fail(w, err)
		return
	}
	id := r.PathValue("id")
	var p *process.Process
	if opts.wait {
		p, err = a.processes.Wait(r.Context(), id, opts.timeout)
	} else {
		p, err = a.processes.Get(id)
	}
	if err != nil {
		a.fail(w, err)
		return
	}
	a.writeProcess(w, http.StatusOK, p, opts.includeOutput)
}

// waitOf reads the wait parameters: whether to wait, and for how long.
func waitOf(query url.Values) (wait bool, timeout time.Duration, err error) {
	what, wait, err := single(query, "wait")
	if err != nil {
		return false, 0, err
	}
	if wait && what != "finished" {
		return false, 0, invalidRequest("wait: %q must be \"finished\"", what)
	}
	if !wait && query.Has("timeout") {
		return false, 0, invalidRequest("timeout: is only valid together with wait")
	}
	seconds, err := integerParameter(query, "timeout", defaultWaitSeconds, 0, maxWaitSeconds)
	if err != nil {
		return false, 0, err
	}
	return wait, time.Duration(seconds) * time.Second, nil
}

// stopProcess is POST /v1/processes/{id}/stop. It asks for the stop and
// answers at once; the runner carries the stop out, and the client learns of
// the end by waiting for the process. The status is 202 when the stop is
// asked for, and 200 when the process had already finished, in which case
// nothing was asked of it.
func (a *api) stopProcess(w http.ResponseWriter, r *http.Request) {
	if _, err := queryOf(r); err != nil {
		a.fail(w, err)
		return
	}
	if err := decodeNoParameters(w, r); err != nil {
		a.fail(w, err)
		return
	}
	p, asked, err := a.processes.Stop(r.PathValue("id"))
	if err != nil {
		a.fail(w, err)
		return
	}
	status := http.StatusOK
	if asked {
		status = http.StatusAccepted
	}
	writeJSON(w, status, processBodyOf(p))
}

// deleteProcess is DELETE /v1/processes/{id}. It removes the records and
// the captured output of a finished process and answers with no content.
func (a *api) deleteProcess(w http.ResponseWriter, r *http.Request) {
	if _, err := queryOf(r); err != nil {
		a.fail(w, err)
		return
	}
	if err := a.processes.Delete(r.PathValue("id")); err != nil {
		a.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
