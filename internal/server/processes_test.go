package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/bhilton/remote-agent/internal/process"
	"github.com/bhilton/remote-agent/internal/tracker"
)

const testStartBody = `{"expected_instance_id":"instance-a","argv":["prog"]}`

// testAPI is the handler over a store of its own.
//
// Its runner cannot be started, so every process finishes at once with the
// outcome start_failed. That is enough here: these tests are about what the
// handlers accept and how they answer, and the packages below have the tests
// with processes that run.
type testAPI struct {
	t       *testing.T
	handler http.Handler
	root    string
	log     *strings.Builder
}

func newTestAPI(t *testing.T) *testAPI {
	t.Helper()
	return newTestAPIWithInfo(t, testInfo)
}

func newTestAPIWithInfo(t *testing.T, info AgentInfo) *testAPI {
	t.Helper()
	root := filepath.Join(t.TempDir(), "processes")
	log := &strings.Builder{}
	logger := slog.New(slog.NewJSONHandler(log, nil))
	processes, err := tracker.New(tracker.Options{
		InstanceID:           info.InstanceID,
		ContainmentAvailable: info.ProcessContainmentAvailable,
		Store:                process.NewStore(root),
		Log:                  logger,
		RunnerCommand: func(process.Dir) *exec.Cmd {
			return exec.Command(filepath.Join(root, "no-such-runner"))
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return &testAPI{t: t, handler: NewHandler(info, processes, logger), root: root, log: log}
}

func (a *testAPI) do(method, target, body string) *httptest.ResponseRecorder {
	a.t.Helper()
	request := httptest.NewRequest(method, target, strings.NewReader(body))
	if method == http.MethodPost && body != "" {
		// Every body of a POST request is JSON, and must say so.
		request.Header.Set("Content-Type", "application/json")
	}
	recorder := httptest.NewRecorder()
	a.handler.ServeHTTP(recorder, request)
	return recorder
}

// start starts a process and returns it as the API reports it.
func (a *testAPI) start(body string) processBody {
	a.t.Helper()
	response := a.do(http.MethodPost, "/v1/processes", body)
	if response.Code != http.StatusCreated {
		a.t.Fatalf("starting %s: status %d, body %s", body, response.Code, response.Body)
	}
	return decodeProcess(a.t, response)
}

func decodeProcess(t *testing.T, response *httptest.ResponseRecorder) processBody {
	t.Helper()
	var p processBody
	if err := json.Unmarshal(response.Body.Bytes(), &p); err != nil {
		t.Fatalf("the body %s is not a process: %v", response.Body, err)
	}
	return p
}

// requireError fails the test unless the response is the error with the
// given status and code, in the documented format.
func requireError(t *testing.T, name string, response *httptest.ResponseRecorder, status int, code string) string {
	t.Helper()
	var body errorBody
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Errorf("%s: the body %q is not an error in the documented format: %v", name, response.Body, err)
		return ""
	}
	if response.Code != status || body.Error.Code != code {
		t.Errorf("%s: got status %d with code %q (%s), want %d with %q", name, response.Code, body.Error.Code, body.Error.Message, status, code)
	}
	if got := response.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("%s: Content-Type = %q, want application/json", name, got)
	}
	return body.Error.Message
}

func TestStartProcess(t *testing.T) {
	api := newTestAPI(t)
	p := api.start(`{"expected_instance_id":"instance-a","argv":["prog","a b"],"labels":{"task":"7"},"env":{"A":"1"}}`)
	if !process.ValidID(p.ID) || p.Capture != (captureBody{Stdout: "file", Stderr: "file"}) || p.Labels["task"] != "7" {
		t.Errorf("got %+v", p)
	}
	if strings.Join(p.Argv, "|") != "prog|a b" || p.AcceptedAt.IsZero() {
		t.Errorf("got %+v", p)
	}
	// The runner of this test cannot be started, which is an outcome of the
	// process and not an error of the request.
	if p.State != process.StateFinished || p.Outcome != process.OutcomeStartFailed || p.Detail == "" {
		t.Errorf("got state %q, outcome %q, detail %q", p.State, p.Outcome, p.Detail)
	}
}

// A process without labels still reports an object, so that a client can
// read a label without checking first.
func TestProcessAlwaysReportsLabels(t *testing.T) {
	api := newTestAPI(t)
	api.start(testStartBody)
	response := api.do(http.MethodGet, "/v1/processes", "")
	if !strings.Contains(response.Body.String(), `"labels":{}`) {
		t.Errorf("the list %s does not hold an empty labels object", response.Body)
	}
}

func TestStartIsSafeToRepeat(t *testing.T) {
	api := newTestAPI(t)
	const request = `{"expected_instance_id":"instance-a","request_id":"r-1","argv":["prog"]}`
	first := api.start(request)

	again := api.do(http.MethodPost, "/v1/processes", request)
	if again.Code != http.StatusOK {
		t.Fatalf("the repeated request has status %d (%s), want 200", again.Code, again.Body)
	}
	if got := decodeProcess(t, again); got.ID != first.ID || got.RequestID != "r-1" {
		t.Errorf("the repeated request gave the process %s, want %s", got.ID, first.ID)
	}

	// The same content written another way is the same request.
	reordered := api.do(http.MethodPost, "/v1/processes", `{"expected_instance_id":"instance-a","argv":["prog"],"capture":{"stderr":"file"},"request_id":"r-1"}`)
	if reordered.Code != http.StatusOK {
		t.Errorf("the same request with its defaults written out has status %d (%s), want 200", reordered.Code, reordered.Body)
	}

	other := api.do(http.MethodPost, "/v1/processes", `{"expected_instance_id":"instance-a","request_id":"r-1","argv":["other"]}`)
	requireError(t, "other content", other, http.StatusConflict, codeRequestIDReused)
}

func TestInvalidStartRequests(t *testing.T) {
	cases := map[string]struct {
		body string
		// mention must be part of the message, so that the client is told
		// which part of its request to change.
		mention string
	}{
		"empty body":               {``, "body"},
		"not JSON":                 {`{"argv":`, "body"},
		"not an object":            {`["prog"]`, "body"},
		"two objects":              {`{"argv":["prog"]} {"argv":["prog"]}`, "one JSON object"},
		"no command":               {`{}`, "argv"},
		"both commands":            {`{"argv":["prog"],"script":"echo"}`, "script"},
		"empty script":             {`{"script":""}`, "script"},
		"missing instance":         {`{"argv":["prog"]}`, "expected_instance_id"},
		"null instance":            {`{"expected_instance_id":null,"argv":["prog"]}`, "expected_instance_id"},
		"empty instance":           {`{"expected_instance_id":"","argv":["prog"]}`, "expected_instance_id"},
		"numeric instance":         {`{"expected_instance_id":1,"argv":["prog"]}`, "expected_instance_id"},
		"empty request ID":         {`{"argv":["prog"],"request_id":""}`, "request_id"},
		"empty cwd":                {`{"argv":["prog"],"cwd":""}`, "cwd"},
		"relative cwd":             {`{"argv":["prog"],"cwd":"work"}`, "cwd"},
		"argv of the wrong type":   {`{"argv":"prog a"}`, "argv"},
		"unknown capture":          {`{"argv":["prog"],"capture":{"stdout":"pipe"}}`, "capture.stdout"},
		"unknown field":            {`{"argv":["prog"],"priority":1}`, "priority"},
		"unknown field in a part":  {`{"argv":["prog"],"capture":{"stdin":"file"}}`, "stdin"},
		"deadline of zero":         {`{"argv":["prog"],"timeout_seconds":0}`, "timeout_seconds"},
		"deadline below zero":      {`{"argv":["prog"],"timeout_seconds":-1}`, "timeout_seconds"},
		"deadline past the limit":  {`{"argv":["prog"],"timeout_seconds":315360001}`, "timeout_seconds"},
		"deadline with a fraction": {`{"argv":["prog"],"timeout_seconds":1.5}`, "body"},
		"deadline as text":         {`{"argv":["prog"],"timeout_seconds":"60"}`, "body"},
		"grace below zero":         {`{"argv":["prog"],"grace_seconds":-1}`, "grace_seconds"},
		"grace past the limit":     {`{"argv":["prog"],"grace_seconds":86401}`, "grace_seconds"},
		"unknown leftover policy":  {`{"argv":["prog"],"leftover_children":"orphan"}`, "leftover_children"},
		"empty leftover policy":    {`{"argv":["prog"],"leftover_children":""}`, "leftover_children"},
		// The agent would look the program up in its own PATH, not in the
		// one the request sets (ADR 0027).
		"program without a directory and PATH": {`{"argv":["a"],"env":{"PATH":"/x"}}`, "full path"},
		// A field of a later milestone changes what the process does.
		// Until it is built it is refused, not dropped.
		"interpreter": {`{"script":"x","interpreter":"sh"}`, "interpreter"},
	}
	api := newTestAPI(t)
	for name, tc := range cases {
		// Declared as JSON in every case, the empty body too: what is
		// wrong with each request is its content.
		response := api.doRequest(http.MethodPost, "/v1/processes", tc.body, map[string]string{"Content-Type": "application/json"})
		message := requireError(t, name, response, http.StatusBadRequest, codeInvalidRequest)
		if !strings.Contains(message, tc.mention) {
			t.Errorf("%s: the message %q does not mention %q", name, message, tc.mention)
		}
	}
	if entries, _ := os.ReadDir(api.root); len(entries) != 0 {
		t.Errorf("refused requests left %d entries in the store", len(entries))
	}
}

func TestStartRequestThatIsTooLarge(t *testing.T) {
	api := newTestAPI(t)
	const prefix = `{"expected_instance_id":"instance-a","script":"`
	body := prefix + strings.Repeat("a", maxStartBody) + `"}`
	requireError(t, "too large", api.do(http.MethodPost, "/v1/processes", body), http.StatusRequestEntityTooLarge, codeRequestTooLarge)

	// A script just under the limit is taken whole.
	fits := prefix + strings.Repeat("a", maxStartBody-len(prefix)-len(`"}`)) + `"}`
	if response := api.do(http.MethodPost, "/v1/processes", fits); response.Code != http.StatusCreated {
		t.Errorf("a body of exactly the limit has status %d, want 201", response.Code)
	}
}

func TestInvalidQueries(t *testing.T) {
	api := newTestAPI(t)
	p := api.start(testStartBody)
	one := "/v1/processes/" + p.ID
	cases := map[string]struct {
		method, target string
	}{
		"parameter on start":         {http.MethodPost, "/v1/processes?dry_run=true"},
		"unknown list parameter":     {http.MethodGet, "/v1/processes?offset=5"},
		"unknown state":              {http.MethodGet, "/v1/processes?state=done"},
		"state twice":                {http.MethodGet, "/v1/processes?state=running&state=finished"},
		"label without a value":      {http.MethodGet, "/v1/processes?label=task"},
		"label without a name":       {http.MethodGet, "/v1/processes?label==7"},
		"limit of zero":              {http.MethodGet, "/v1/processes?limit=0"},
		"limit below zero":           {http.MethodGet, "/v1/processes?limit=-1"},
		"limit above the largest":    {http.MethodGet, "/v1/processes?limit=1001"},
		"limit with a fraction":      {http.MethodGet, "/v1/processes?limit=1.5"},
		"limit that is no number":    {http.MethodGet, "/v1/processes?limit=all"},
		"empty limit":                {http.MethodGet, "/v1/processes?limit="},
		"limit twice":                {http.MethodGet, "/v1/processes?limit=1&limit=2"},
		"position that is no ID":     {http.MethodGet, "/v1/processes?after=first"},
		"position in lower case":     {http.MethodGet, "/v1/processes?after=" + strings.ToLower(p.ID)},
		"position that is longer":    {http.MethodGet, "/v1/processes?after=" + p.ID + "0"},
		"empty position":             {http.MethodGet, "/v1/processes?after="},
		"position twice":             {http.MethodGet, "/v1/processes?after=" + p.ID + "&after=" + p.ID},
		"unknown process parameter":  {http.MethodGet, one + "?verbose=1"},
		"wait for something else":    {http.MethodGet, one + "?wait=started"},
		"timeout without wait":       {http.MethodGet, one + "?timeout=5"},
		"timeout below zero":         {http.MethodGet, one + "?wait=finished&timeout=-1"},
		"timeout above the limit":    {http.MethodGet, one + "?wait=finished&timeout=3601"},
		"timeout with a fraction":    {http.MethodGet, one + "?wait=finished&timeout=1.5"},
		"timeout that is no number":  {http.MethodGet, one + "?wait=finished&timeout=soon"},
		"mistyped timeout":           {http.MethodGet, one + "?wait=finished&timeuot=5"},
		"offset below zero":          {http.MethodGet, one + "/stdout?offset=-1"},
		"offset that is no number":   {http.MethodGet, one + "/stdout?offset=end"},
		"offset twice":               {http.MethodGet, one + "/stdout?offset=1&offset=2"},
		"follow that is no boolean":  {http.MethodGet, one + "/stderr?follow=yes"},
		"unknown output parameter":   {http.MethodGet, one + "/stdout?tail=10"},
		"query that cannot be read":  {http.MethodGet, one + "?wait=%zz"},
		"range written as parameter": {http.MethodGet, one + "/stdout?range=0-10"},
	}
	for name, tc := range cases {
		requireError(t, name, api.do(tc.method, tc.target, testStartBody), http.StatusBadRequest, codeInvalidRequest)
	}
}

func TestUnknownProcess(t *testing.T) {
	api := newTestAPI(t)
	for _, target := range []string{
		"/v1/processes/01ARYZ6S410000000000000000",
		"/v1/processes/01ARYZ6S410000000000000000?wait=finished&timeout=1",
		"/v1/processes/01ARYZ6S410000000000000000/stdout",
		"/v1/processes/01ARYZ6S410000000000000000/stderr?follow=true",
		"/v1/processes/not-an-id",
		"/v1/processes/not-an-id/stdout",
	} {
		requireError(t, target, api.do(http.MethodGet, target, ""), http.StatusNotFound, codeProcessNotFound)
	}
}

// A start request reports what the process was started with, the defaults
// included, so that a client need not know them.
func TestStartReportsDeadlineGraceAndLeftoverPolicy(t *testing.T) {
	api := newTestAPI(t)
	defaults := api.start(testStartBody)
	if defaults.TimeoutSeconds != 0 || defaults.GraceSeconds != process.DefaultGraceSeconds || defaults.LeftoverChildren != process.LeftoverStop {
		t.Errorf("defaults: timeout %d, grace %d, leftover children %q", defaults.TimeoutSeconds, defaults.GraceSeconds, defaults.LeftoverChildren)
	}
	given := api.start(`{"expected_instance_id":"instance-a","argv":["prog"],"timeout_seconds":90,"grace_seconds":0,"leftover_children":"keep"}`)
	if given.TimeoutSeconds != 90 || given.GraceSeconds != 0 || given.LeftoverChildren != process.LeftoverKeep {
		t.Errorf("given: timeout %d, grace %d, leftover children %q", given.TimeoutSeconds, given.GraceSeconds, given.LeftoverChildren)
	}
}

// A default that is spelled out is the same request as one that leaves it
// out, so a repeat in either form is recognized.
func TestRepeatedStartWithDefaultsSpelledOut(t *testing.T) {
	api := newTestAPI(t)
	first := api.start(`{"expected_instance_id":"instance-a","request_id":"r-1","argv":["prog"]}`)
	again := api.do(http.MethodPost, "/v1/processes", `{"expected_instance_id":"instance-a","request_id":"r-1","argv":["prog"],"grace_seconds":10,"leftover_children":"stop"}`)
	if again.Code != http.StatusOK || decodeProcess(t, again).ID != first.ID {
		t.Errorf("the repeat has status %d and body %s, want 200 with process %s", again.Code, again.Body, first.ID)
	}
	other := api.do(http.MethodPost, "/v1/processes", `{"expected_instance_id":"instance-a","request_id":"r-1","argv":["prog"],"grace_seconds":11}`)
	requireError(t, "another grace period", other, http.StatusConflict, codeRequestIDReused)
}

// running records a process whose runner is alive, without starting
// anything: the test holds the runner lock, which is all the agent looks at.
func (a *testAPI) running() string {
	a.t.Helper()
	const id = "01ARYZ6S410000000000000000"
	request := &process.Request{Argv: []string{"prog"}}
	if err := request.Normalize(); err != nil {
		a.t.Fatal(err)
	}
	dir, err := process.NewStore(a.root).Create(id, request, testInfo.StartedAt, "")
	if err != nil {
		a.t.Fatal(err)
	}
	unlock, err := dir.LockRunner()
	if err != nil {
		a.t.Fatal(err)
	}
	a.t.Cleanup(unlock)
	return id
}

func TestStop(t *testing.T) {
	api := newTestAPI(t)
	id := api.running()
	stop := "/v1/processes/" + id + "/stop"

	first := api.do(http.MethodPost, stop, "")
	if first.Code != http.StatusAccepted {
		t.Fatalf("stop: status %d, body %s, want 202", first.Code, first.Body)
	}
	p := decodeProcess(t, first)
	if p.State == process.StateFinished || p.Stop == nil || p.Stop.Reason != process.StopClient || p.Stop.Forced || p.Stop.RequestedAt.IsZero() {
		t.Errorf("the answer is %s, want a process that is not finished with the stop on record", first.Body)
	}
	// A repeat changes nothing: the first request stands.
	again := api.do(http.MethodPost, stop, "{}")
	if again.Code != http.StatusAccepted || !decodeProcess(t, again).Stop.RequestedAt.Equal(p.Stop.RequestedAt) {
		t.Errorf("the repeat has status %d and body %s, want 202 with the first request's time", again.Code, again.Body)
	}

	requireError(t, "parameter", api.do(http.MethodPost, stop+"?force=true", ""), http.StatusBadRequest, codeInvalidRequest)
	requireError(t, "field", api.do(http.MethodPost, stop, `{"grace_seconds":0}`), http.StatusBadRequest, codeInvalidRequest)
	requireError(t, "not an object", api.do(http.MethodPost, stop, `[]`), http.StatusBadRequest, codeInvalidRequest)
	requireError(t, "unknown process", api.do(http.MethodPost, "/v1/processes/01ARYZ6S41ZZZZZZZZZZZZZZZZ/stop", ""), http.StatusNotFound, codeProcessNotFound)
	wrong := api.do(http.MethodGet, stop, "")
	requireError(t, "method", wrong, http.StatusMethodNotAllowed, codeMethodNotAllowed)
	if got := wrong.Header().Get("Allow"); got != "POST" {
		t.Errorf("Allow = %q, want POST", got)
	}
}

// Stopping a process that has finished asks nothing of it and answers with
// the process as it is.
func TestStopOfAFinishedProcess(t *testing.T) {
	api := newTestAPI(t)
	finished := api.start(testStartBody)
	response := api.do(http.MethodPost, "/v1/processes/"+finished.ID+"/stop", "")
	if response.Code != http.StatusOK {
		t.Fatalf("status %d, body %s, want 200", response.Code, response.Body)
	}
	if p := decodeProcess(t, response); p.Outcome != process.OutcomeStartFailed || p.Stop != nil {
		t.Errorf("the answer is %s, want the process unchanged", response.Body)
	}
}

func TestDelete(t *testing.T) {
	api := newTestAPI(t)
	finished := api.start(`{"expected_instance_id":"instance-a","request_id":"r-1","argv":["prog"]}`)
	one := "/v1/processes/" + finished.ID

	requireError(t, "parameter", api.do(http.MethodDelete, one+"?force=true", ""), http.StatusBadRequest, codeInvalidRequest)
	response := api.do(http.MethodDelete, one, "")
	if response.Code != http.StatusNoContent || response.Body.Len() != 0 {
		t.Fatalf("delete: status %d, body %q, want 204 and no body", response.Code, response.Body)
	}
	requireError(t, "get after delete", api.do(http.MethodGet, one, ""), http.StatusNotFound, codeProcessNotFound)
	requireError(t, "delete again", api.do(http.MethodDelete, one, ""), http.StatusNotFound, codeProcessNotFound)
	if entries, _ := os.ReadDir(api.root); len(entries) != 0 {
		t.Errorf("the removed process left %d entries in the store", len(entries))
	}
	// The request ID is free again: the same request starts a new process.
	if again := api.start(`{"expected_instance_id":"instance-a","request_id":"r-1","argv":["prog"]}`); again.ID == finished.ID {
		t.Error("a start with the request ID of a removed process returned the removed process")
	}
}

// A process that has not finished is not removed: its runner and its
// command are using what would be removed.
func TestDeleteOfAProcessThatHasNotFinished(t *testing.T) {
	api := newTestAPI(t)
	id := api.running()
	requireError(t, "delete", api.do(http.MethodDelete, "/v1/processes/"+id, ""), http.StatusConflict, codeNotFinished)
	if response := api.do(http.MethodGet, "/v1/processes/"+id, ""); response.Code != http.StatusOK {
		t.Errorf("the process is gone after a refused delete: status %d", response.Code)
	}
}

func TestGetAndWait(t *testing.T) {
	api := newTestAPI(t)
	p := api.start(testStartBody)
	for _, target := range []string{"/v1/processes/" + p.ID, "/v1/processes/" + p.ID + "?wait=finished", "/v1/processes/" + p.ID + "?wait=finished&timeout=3600"} {
		response := api.do(http.MethodGet, target, "")
		if response.Code != http.StatusOK {
			t.Fatalf("%s: status %d, body %s", target, response.Code, response.Body)
		}
		if got := decodeProcess(t, response); got.ID != p.ID || got.State != process.StateFinished {
			t.Errorf("%s: got %+v", target, got)
		}
	}
}

func TestListFilters(t *testing.T) {
	api := newTestAPI(t)
	smoke := api.start(`{"expected_instance_id":"instance-a","argv":["prog"],"labels":{"suite":"smoke","run":"1"}}`)
	full := api.start(`{"expected_instance_id":"instance-a","argv":["prog"],"labels":{"suite":"full","run":"1"}}`)
	cases := map[string][]string{
		"":                              {smoke.ID, full.ID},
		"?state=finished":               {smoke.ID, full.ID},
		"?state=running":                {},
		"?label=suite=smoke":            {smoke.ID},
		"?label=run=1":                  {smoke.ID, full.ID},
		"?label=run=1&label=suite=full": {full.ID},
		"?label=suite=":                 {},
	}
	for query, want := range cases {
		response := api.do(http.MethodGet, "/v1/processes"+query, "")
		var list processListBody
		if err := json.Unmarshal(response.Body.Bytes(), &list); err != nil || response.Code != http.StatusOK {
			t.Fatalf("%q: status %d, body %s (%v)", query, response.Code, response.Body, err)
		}
		got := []string{}
		for _, p := range list.Processes {
			got = append(got, p.ID)
		}
		if strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("%q: got %v, want %v", query, got, want)
		}
	}
	// A list with nothing in it is an empty list, not null.
	if body := api.do(http.MethodGet, "/v1/processes?state=running", "").Body.String(); !strings.Contains(body, `"processes":[]`) {
		t.Errorf("an empty list is written as %s", body)
	}
}

func TestOutput(t *testing.T) {
	api := newTestAPI(t)
	p := api.start(testStartBody)
	stdout := "/v1/processes/" + p.ID + "/stdout"
	// The process of this test never ran, so the test writes what a process
	// would have.
	if err := os.WriteFile(process.Dir(filepath.Join(api.root, p.ID)).StdoutFile(), []byte("0123456789"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		target, want string
		// length is the Content-Length header; a followed read has none,
		// because its length is not known when it begins.
		length string
	}{
		"whole":                {stdout, "0123456789", "10"},
		"from an offset":       {stdout + "?offset=4", "456789", "6"},
		"from the end":         {stdout + "?offset=10", "", "0"},
		"follow=false":         {stdout + "?offset=8&follow=false", "89", "2"},
		"followed to the end":  {stdout + "?follow=true", "0123456789", ""},
		"followed from offset": {stdout + "?follow=true&offset=9", "9", ""},
		"stderr has no file":   {"/v1/processes/" + p.ID + "/stderr", "", "0"},
	}
	for name, tc := range cases {
		response := api.do(http.MethodGet, tc.target, "")
		if response.Code != http.StatusOK || response.Body.String() != tc.want {
			t.Errorf("%s: status %d with %q, want 200 with %q", name, response.Code, response.Body, tc.want)
		}
		if got := response.Header().Get("Content-Type"); got != "application/octet-stream" {
			t.Errorf("%s: Content-Type = %q, want application/octet-stream", name, got)
		}
		if got := response.Header().Get("Content-Length"); got != tc.length {
			t.Errorf("%s: Content-Length = %q, want %q", name, got, tc.length)
		}
	}

	requireError(t, "past the end", api.do(http.MethodGet, stdout+"?offset=11", ""), http.StatusRequestedRangeNotSatisfiable, codeOffsetOutOfRange)
	requireError(t, "past the end, followed", api.do(http.MethodGet, stdout+"?offset=11&follow=true", ""), http.StatusRequestedRangeNotSatisfiable, codeOffsetOutOfRange)
}

func TestOutputThatIsNotCaptured(t *testing.T) {
	api := newTestAPI(t)
	merged := api.start(`{"expected_instance_id":"instance-a","argv":["prog"],"capture":{"stderr":"stdout"}}`)
	discarded := api.start(`{"expected_instance_id":"instance-a","argv":["prog"],"capture":{"stdout":"discard","stderr":"discard"}}`)
	for _, target := range []string{
		"/v1/processes/" + merged.ID + "/stderr",
		"/v1/processes/" + discarded.ID + "/stdout",
		"/v1/processes/" + discarded.ID + "/stderr?follow=true",
	} {
		requireError(t, target, api.do(http.MethodGet, target, ""), http.StatusNotFound, codeOutputNotCaptured)
	}
	if merged.Stderr != nil || merged.Stdout == nil || discarded.Stdout != nil {
		t.Errorf("the processes report streams that are not captured: %+v, %+v", merged, discarded)
	}
}

// An error the handlers do not know is the agent's own failure. It is
// answered in the documented format and written to the agent's log, where
// whoever operates the agent finds it.
func TestUnknownErrorsAreInternal(t *testing.T) {
	var log strings.Builder
	recorder := httptest.NewRecorder()
	(&api{log: slog.New(slog.NewJSONHandler(&log, nil))}).fail(recorder, errors.New("the disk is gone"))
	message := requireError(t, "unknown error", recorder, http.StatusInternalServerError, codeInternal)
	if !strings.Contains(log.String(), "the disk is gone") {
		t.Errorf("the log %q does not hold the error", log.String())
	}
	if message != "the disk is gone" {
		t.Errorf("the message %q does not match the error", message)
	}
}

// A file request that fails for a reason with no code of its own is about
// the path the client sent. The client is told what the operating system
// said, and it is logged, because it may be a fault of the machine.
func TestFileErrorsWithoutACodeKeepTheirMessage(t *testing.T) {
	checkWriteFailure(t, syscall.EIO, codeInternal)
	// Matching the operating system's wording alone would misclassify this.
	checkWriteFailure(t, errors.New(syscall.ENOSPC.Error()), codeInternal)
}

func TestFullDisk(t *testing.T) {
	checkWriteFailure(t, syscall.ENOSPC, "disk_full")
}

func checkWriteFailure(t *testing.T, cause error, code string) {
	t.Helper()
	for name, fail := range map[string]func(*api, http.ResponseWriter, error){
		"state":  (*api).fail,
		"upload": (*api).failFile,
	} {
		t.Run(name, func(t *testing.T) {
			var log strings.Builder
			a := &api{log: slog.New(slog.NewJSONHandler(&log, nil))}
			recorder := httptest.NewRecorder()
			err := fmt.Errorf("%s: %w", name, &fs.PathError{Op: "write", Path: "/data/big.bin", Err: cause})
			fail(a, recorder, err)
			message := requireError(t, name, recorder, http.StatusInternalServerError, code)
			if message != err.Error() {
				t.Errorf("the message is %q, want %q", message, err.Error())
			}
			var entry struct{ Level, Error string }
			if json.Unmarshal([]byte(log.String()), &entry) != nil || entry.Level != "ERROR" || entry.Error != err.Error() {
				t.Errorf("the log %q does not hold the failure %q", log.String(), err)
			}
		})
	}
}

func TestInvalidProcessOptionsBeforeStart(t *testing.T) {
	api := newTestAPI(t)
	const body = `{"expected_instance_id":"instance-a","request_id":"test","argv":["prog"]}`
	for _, query := range []string{"wait=started", "timeout=0", "wait=finished&timeout=3601", "include_output=yes", "include_output=", "include_output=true&include_output=false"} {
		requireError(t, query, api.do(http.MethodPost, "/v1/processes?"+query, body), http.StatusBadRequest, codeInvalidRequest)
	}
	// A rejected request must leave its request ID free.
	api.start(body)
}

func TestInlineOutputFields(t *testing.T) {
	api := newTestAPI(t)
	p := api.start(testStartBody)
	for _, query := range []string{"", "?include_output=false", "?wait=finished&timeout=0&include_output=true"} {
		response := api.do(http.MethodGet, "/v1/processes/"+p.ID+query, "")
		var got struct{ Stdout, Stderr map[string]any }
		if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		for _, stream := range []map[string]any{got.Stdout, got.Stderr} {
			want := map[string]any{"size": float64(0)}
			if strings.Contains(query, "include_output=true") {
				want["data"] = ""
				want["more"] = false
			}
			if !maps.Equal(stream, want) {
				t.Errorf("%s: got %v, want %v", query, stream, want)
			}
		}
	}
}

func TestInlineOutputFailureKeepsProcess(t *testing.T) {
	api := newTestAPI(t)
	const body = `{"expected_instance_id":"instance-a","request_id":"read","argv":["prog"]}`
	p := api.start(body)
	if err := os.Mkdir(process.Dir(filepath.Join(api.root, p.ID)).StderrFile(), 0o700); err != nil {
		t.Fatal(err)
	}
	requireError(t, "lookup", api.do(http.MethodGet, "/v1/processes/"+p.ID+"?include_output=true", ""), http.StatusInternalServerError, codeInternal)
	requireError(t, "repeat", api.do(http.MethodPost, "/v1/processes?include_output=true", body), http.StatusInternalServerError, codeInternal)
	again := api.do(http.MethodPost, "/v1/processes", body)
	if again.Code != http.StatusOK || decodeProcess(t, again).ID != p.ID {
		t.Errorf("retry returned %d %s", again.Code, again.Body)
	}
}

func TestContainmentUnavailable(t *testing.T) {
	info := testInfo
	info.ProcessContainment = "cgroup"
	info.ProcessContainmentAvailable = false
	api := newTestAPIWithInfo(t, info)
	response := api.do(http.MethodGet, "/v1/agent", "")
	if !strings.Contains(response.Body.String(), `"process_containment_available":false`) {
		t.Errorf("missing false readiness in %s", response.Body)
	}
	response = api.do(http.MethodPost, "/v1/processes", testStartBody)
	requireError(t, "start", response, http.StatusServiceUnavailable, "containment_unavailable")
	response = api.do(http.MethodPost, "/v1/processes", `{"expected_instance_id":"other","argv":["prog"]}`)
	requireError(t, "mismatch", response, http.StatusConflict, "agent_instance_changed")
}
