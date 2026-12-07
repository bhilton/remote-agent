package acceptance

import (
	"net/http"
	"strings"
	"testing"
)

const (
	goodAgent = `{"version":"1.5.0","os":"linux","arch":"amd64","started_at":"2026-12-07T10:15:00.123Z","developer_mode":true,` +
		`"boot_id":"linux:6f1c3c0e","boot_mode":"normal"}`
	notFound  = `{"error":{"code":"not_found","message":"no such endpoint"}}`
	wrongVerb = `{"error":{"code":"method_not_allowed","message":"not supported"}}`

	goodProcess = `{"id":"01ARYZ6S410000000000000000","request_id":"r-1","state":"finished","outcome":"exited","exit_code":3,` +
		`"accepted_at":"2026-12-07T10:15:00Z","started_at":"2026-12-07T10:15:00.02Z","finished_at":"2026-12-07T10:15:03Z","pid":4312,` +
		`"argv":["prog","a b"],"capture":{"stdout":"file","stderr":"stdout"},"labels":{"task":"7"},"stdout":{"size":12},` +
		`"grace_seconds":10,"leftover_children":"stop","leftover_children_stopped":0}`
	stoppedProcess = `{"id":"01ARYZ6S410000000000000000","state":"finished","outcome":"timed_out","accepted_at":"2026-12-07T10:15:00Z",` +
		`"capture":{"stdout":"file","stderr":"file"},"labels":{},"timeout_seconds":90,"grace_seconds":0,"leftover_children":"keep",` +
		`"leftover_children_stopped":2,"stop":{"reason":"timeout","requested_at":"2026-12-07T10:16:30Z","forced":true}}`
	interruptedProcess = `{"id":"01ARYZ6S410000000000000000","state":"finished","outcome":"interrupted","interrupt_reason":"reboot",` +
		`"detail":"the system was restarted","accepted_at":"2026-12-07T10:15:00Z","finished_at":"2026-12-07T10:20:00Z",` +
		`"capture":{"stdout":"file","stderr":"file"},"labels":{},"grace_seconds":10,"leftover_children":"stop","leftover_children_stopped":0}`
	onePath = "/v1/processes/01ARYZ6S410000000000000000"
)

// apiError is an error body with the given code.
func apiError(code string) string {
	return `{"error":{"code":"` + code + `","message":"x"}}`
}

// checkStreamExample runs the check for byte streams on a made-up response.
func checkStreamExample(t *testing.T, method, path string, status int) error {
	t.Helper()
	api, err := loadAPIDocument()
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest(method, "http://127.0.0.1:50123"+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	return api.checkStream(request, status)
}

// checkExample runs the check on a made-up response.
func checkExample(t *testing.T, method, path string, status int, header http.Header, body string) error {
	t.Helper()
	api, err := loadAPIDocument()
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest(method, "http://127.0.0.1:50123"+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	return api.check(request, status, header, []byte(body))
}

func jsonHeader() http.Header {
	return http.Header{"Content-Type": {"application/json"}}
}

func TestCheckAcceptsDocumentedResponses(t *testing.T) {
	covers(t, "QA-1", "ADR 0022")
	allow := jsonHeader()
	allow.Set("Allow", "GET")
	cases := map[string]struct {
		method, path string
		status       int
		header       http.Header
		body         string
	}{
		"agent":          {http.MethodGet, "/v1/agent", 200, jsonHeader(), goodAgent},
		"internal error": {http.MethodGet, "/v1/agent", 500, jsonHeader(), `{"error":{"code":"internal","message":"x"}}`},
		"unknown path":   {http.MethodGet, "/v1/nothing", 404, jsonHeader(), notFound},
		"wrong method":   {http.MethodPost, "/v1/agent", 405, allow, wrongVerb},

		"process started":    {http.MethodPost, "/v1/processes", 201, jsonHeader(), goodProcess},
		"start repeated":     {http.MethodPost, "/v1/processes", 200, jsonHeader(), goodProcess},
		"start refused":      {http.MethodPost, "/v1/processes", 400, jsonHeader(), apiError("invalid_request")},
		"request ID reused":  {http.MethodPost, "/v1/processes", 409, jsonHeader(), apiError("request_id_reused")},
		"start too large":    {http.MethodPost, "/v1/processes", 413, jsonHeader(), apiError("request_too_large")},
		"process":            {http.MethodGet, onePath + "?wait=finished&timeout=5", 200, jsonHeader(), goodProcess},
		"accepted process":   {http.MethodGet, onePath, 200, jsonHeader(), `{"id":"X","state":"accepted","accepted_at":"2026-12-07T10:15:00Z","capture":{"stdout":"discard","stderr":"discard"},"labels":{},"grace_seconds":10,"leftover_children":"stop","leftover_children_stopped":0}`},
		"unknown process":    {http.MethodGet, onePath, 404, jsonHeader(), apiError("process_not_found")},
		"list":               {http.MethodGet, "/v1/processes?state=running", 200, jsonHeader(), `{"processes":[` + goodProcess + `,` + goodProcess + `]}`},
		"empty list":         {http.MethodGet, "/v1/processes", 200, jsonHeader(), `{"processes":[]}`},
		"output not there":   {http.MethodGet, onePath + "/stderr", 404, jsonHeader(), apiError("output_not_captured")},
		"offset past output": {http.MethodGet, onePath + "/stdout?offset=99", 416, jsonHeader(), apiError("offset_out_of_range")},

		"stop asked for":      {http.MethodPost, onePath + "/stop", 202, jsonHeader(), stoppedProcess},
		"stop after the end":  {http.MethodPost, onePath + "/stop", 200, jsonHeader(), goodProcess},
		"stop of no process":  {http.MethodPost, onePath + "/stop", 404, jsonHeader(), apiError("process_not_found")},
		"interrupted process": {http.MethodGet, onePath, 200, jsonHeader(), interruptedProcess},
		"removed":             {http.MethodDelete, onePath, 204, http.Header{}, ``},
		"removal refused":     {http.MethodDelete, onePath, 409, jsonHeader(), apiError("process_not_finished")},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if err := checkExample(t, tc.method, tc.path, tc.status, tc.header, tc.body); err != nil {
				t.Errorf("a documented response was refused: %v", err)
			}
		})
	}
}

// One wrong response for each rule of the check. If a library upgrade makes
// one of these pass, the suite would no longer notice that kind of mistake
// in the agent.
func TestCheckRefusesWrongResponses(t *testing.T) {
	covers(t, "QA-1", "ADR 0022")
	agent := func(change func(string) string) string { return change(goodAgent) }
	process := func(change func(string) string) string { return change(goodProcess) }
	replace := func(old, new string) func(string) string {
		return func(s string) string {
			if !strings.Contains(s, old) {
				t.Fatalf("the example does not contain %s", old)
			}
			return strings.Replace(s, old, new, 1)
		}
	}
	allow := jsonHeader()
	allow.Set("Allow", "GET")
	cases := map[string]struct {
		method, path string
		status       int
		header       http.Header
		body         string
		// want is part of the expected reason. Without it a response
		// refused for another reason would hide a rule that stopped
		// working.
		want string
	}{
		"undocumented property":        {http.MethodGet, "/v1/agent", 200, jsonHeader(), agent(replace(`"os"`, `"hostname":"x","os"`)), `property "hostname" is unsupported`},
		"misspelled property":          {http.MethodGet, "/v1/agent", 200, jsonHeader(), agent(replace(`"started_at"`, `"start_time"`)), `property "start_time" is unsupported`},
		"missing property":             {http.MethodGet, "/v1/agent", 200, jsonHeader(), agent(replace(`"arch":"amd64",`, ``)), `property "arch" is missing`},
		"wrong type":                   {http.MethodGet, "/v1/agent", 200, jsonHeader(), agent(replace(`true`, `"yes"`)), `value must be a boolean`},
		"value outside the enum":       {http.MethodGet, "/v1/agent", 200, jsonHeader(), agent(replace(`"linux"`, `"plan9"`)), `not one of the allowed values`},
		"time that is not RFC 3339":    {http.MethodGet, "/v1/agent", 200, jsonHeader(), agent(replace(`2026-12-07T10:15:00.123Z`, `7 December 2026`)), `format "date-time"`},
		"empty version":                {http.MethodGet, "/v1/agent", 200, jsonHeader(), agent(replace(`1.5.0`, ``)), `minimum string length is 1`},
		"empty body":                   {http.MethodGet, "/v1/agent", 200, jsonHeader(), ``, `failed to decode response body`},
		"null body":                    {http.MethodGet, "/v1/agent", 200, jsonHeader(), `null`, `not nullable`},
		"body that is not JSON":        {http.MethodGet, "/v1/agent", 200, jsonHeader(), `version=1.5.0`, `failed to decode response body`},
		"wrong content type":           {http.MethodGet, "/v1/agent", 200, http.Header{"Content-Type": {"text/plain"}}, goodAgent, `Content-Type has unexpected value`},
		"no content type":              {http.MethodGet, "/v1/agent", 200, http.Header{}, goodAgent, `Content-Type has unexpected value`},
		"undocumented status":          {http.MethodGet, "/v1/agent", 418, jsonHeader(), notFound, `status is not supported`},
		"undocumented success status":  {http.MethodGet, "/v1/agent", 201, jsonHeader(), goodAgent, `status is not supported`},
		"error with extra property":    {http.MethodGet, "/v1/agent", 500, jsonHeader(), `{"error":{"code":"internal","message":"x","stack":"y"}}`, `property "stack" is unsupported`},
		"error without message":        {http.MethodGet, "/v1/agent", 500, jsonHeader(), `{"error":{"code":"internal"}}`, `property "message" is missing`},
		"unknown path answered":        {http.MethodGet, "/v1/nothing", 200, jsonHeader(), goodAgent, `status must be 404`},
		"unknown path, wrong code":     {http.MethodGet, "/v1/nothing", 404, jsonHeader(), wrongVerb, `error.code is "method_not_allowed"`},
		"unknown path, plain text":     {http.MethodGet, "/v1/nothing", 404, http.Header{"Content-Type": {"text/plain"}}, `404 page not found`, `Content-Type of an error`},
		"unknown path, wrong shape":    {http.MethodGet, "/v1/nothing", 404, jsonHeader(), `{"error":"not_found"}`, `does not match the Error schema`},
		"wrong method answered 404":    {http.MethodPost, "/v1/agent", 404, jsonHeader(), notFound, `no Allow header`},
		"wrong method, no Allow":       {http.MethodPost, "/v1/agent", 405, jsonHeader(), wrongVerb, `no Allow header`},
		"wrong method, wrong code":     {http.MethodPost, "/v1/agent", 405, allow, notFound, `error.code is "not_found"`},
		"HEAD cannot be checked":       {http.MethodHead, "/v1/agent", 200, jsonHeader(), ``, `HEAD requests cannot be checked`},
		"redirect cannot be checked":   {http.MethodGet, "/v1/agent", 301, jsonHeader(), ``, `status 301 cannot be checked`},
		"path with a doubled slash":    {http.MethodGet, "/v1//agent", 200, jsonHeader(), goodAgent, `status must be 404`},
		"path with a trailing slash":   {http.MethodGet, "/v1/agent/", 200, jsonHeader(), goodAgent, `status must be 404`},
		"path outside the version":     {http.MethodGet, "/agent", 200, jsonHeader(), goodAgent, `status must be 404`},
		"duplicate property in a body": {http.MethodGet, "/v1/agent", 200, jsonHeader(), agent(replace(`"os":"linux"`, `"os":"linux","os":"linux"`)), `duplicate object member name`},

		"process with extra property":  {http.MethodGet, onePath, 200, jsonHeader(), process(replace(`"pid"`, `"runner_pid":1,"pid"`)), `property "runner_pid" is unsupported`},
		"process without labels":       {http.MethodGet, onePath, 200, jsonHeader(), process(replace(`"labels":{"task":"7"},`, ``)), `property "labels" is missing`},
		"process in an unknown state":  {http.MethodGet, onePath, 200, jsonHeader(), process(replace(`"finished"`, `"done"`)), `not one of the allowed values`},
		"process with unknown outcome": {http.MethodGet, onePath, 200, jsonHeader(), process(replace(`"exited"`, `"killed"`)), `not one of the allowed values`},
		"exit code as text":            {http.MethodGet, onePath, 200, jsonHeader(), process(replace(`"exit_code":3`, `"exit_code":"3"`)), `value must be an integer`},
		"label that is not text":       {http.MethodGet, onePath, 200, jsonHeader(), process(replace(`"7"`, `7`)), `value must be a string`},
		"extra property in capture":    {http.MethodGet, onePath, 200, jsonHeader(), process(replace(`"stderr":"stdout"`, `"stderr":"stdout","stdin":"file"`)), `property "stdin" is unsupported`},
		"output size below zero":       {http.MethodGet, onePath, 200, jsonHeader(), process(replace(`"size":12`, `"size":-1`)), `number must be at least 0`},
		"null in place of a list":      {http.MethodGet, "/v1/processes", 200, jsonHeader(), `{"processes":null}`, `not nullable`},
		"list without its property":    {http.MethodGet, "/v1/processes", 200, jsonHeader(), `[]`, `value must be an object`},
		"start answered 202":           {http.MethodPost, "/v1/processes", 202, jsonHeader(), goodProcess, `status is not supported`},
		"output sent as JSON":          {http.MethodGet, onePath + "/stdout", 200, jsonHeader(), `"bytes"`, `Content-Type has unexpected value`},
		"process without grace period": {http.MethodGet, onePath, 200, jsonHeader(), process(replace(`"grace_seconds":10,`, ``)), `property "grace_seconds" is missing`},
		"unknown leftover policy":      {http.MethodGet, onePath, 200, jsonHeader(), process(replace(`"leftover_children":"stop"`, `"leftover_children":"kill"`)), `not one of the allowed values`},
		"stop for an unknown reason":   {http.MethodPost, onePath + "/stop", 202, jsonHeader(), strings.Replace(stoppedProcess, `"reason":"timeout"`, `"reason":"signal"`, 1), `not one of the allowed values`},
		"stop without its time":        {http.MethodPost, onePath + "/stop", 202, jsonHeader(), strings.Replace(stoppedProcess, `"requested_at":"2026-12-07T10:16:30Z",`, ``, 1), `property "requested_at" is missing`},
		"stop answered 201":            {http.MethodPost, onePath + "/stop", 201, jsonHeader(), goodProcess, `status is not supported`},
		"unknown interrupt reason":     {http.MethodGet, onePath, 200, jsonHeader(), strings.Replace(interruptedProcess, `"reboot"`, `"crash"`, 1), `not one of the allowed values`},
		"removal answered with a body": {http.MethodDelete, onePath, 204, jsonHeader(), goodProcess, `without a body`},
		"removal answered 200":         {http.MethodDelete, onePath, 200, jsonHeader(), ``, `status is not supported`},
		"kill is not documented":       {http.MethodPost, onePath + "/kill", 200, jsonHeader(), goodProcess, `status must be 404`},
		"put is not documented":        {http.MethodPut, onePath, 200, jsonHeader(), goodProcess, `no Allow header`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			err := checkExample(t, tc.method, tc.path, tc.status, tc.header, tc.body)
			if err == nil {
				t.Fatal("the check accepted a response that does not match the document")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("refused for another reason than %q: %v", tc.want, err)
			}
		})
	}
}

// Captured output is a byte stream, which the transport hands on unread. The
// document must still say that the operation answers with one.
func TestCheckOfByteStreams(t *testing.T) {
	covers(t, "QA-1", "ADR 0022")
	for _, path := range []string{onePath + "/stdout", onePath + "/stderr?follow=true&offset=5"} {
		if err := checkStreamExample(t, http.MethodGet, path, 200); err != nil {
			t.Errorf("a documented byte stream on %s was refused: %v", path, err)
		}
	}
	cases := map[string]struct {
		method, path string
		status       int
		want         string
	}{
		"where the document has JSON":    {http.MethodGet, "/v1/agent", 200, `describes no byte stream`},
		"with an undocumented status":    {http.MethodGet, onePath + "/stdout", 206, `status is not supported`},
		"as an error":                    {http.MethodGet, onePath + "/stdout", 404, `describes no byte stream`},
		"on an unknown path":             {http.MethodGet, onePath + "/stdin", 200, `matches no documented operation`},
		"with an undocumented method":    {http.MethodPut, onePath + "/stdout", 200, `matches no documented operation`},
		"on the process, not its output": {http.MethodGet, onePath, 200, `describes no byte stream`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			err := checkStreamExample(t, tc.method, tc.path, tc.status)
			if err == nil {
				t.Fatal("the check accepted a byte stream that the document does not describe")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("refused for another reason than %q: %v", tc.want, err)
			}
		})
	}
}
