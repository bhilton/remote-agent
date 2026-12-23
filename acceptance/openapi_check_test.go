package acceptance

import (
	"net/http"
	"strings"
	"testing"
)

const (
	goodAgent = `{"version":"1.5.0","os":"linux","arch":"amd64","instance_id":"instance-a","started_at":"2026-12-07T10:15:00.123Z","developer_mode":true,"request_index_complete":true,"process_containment":"process_group","process_containment_available":true,"process_cleanup_ready":true,` +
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

	goodFile = `{"path":"/var/log/tests/a.log","type":"file","size":12,"modified_at":"2026-12-07T10:15:00.5Z","mode":"0644"}`
	goodSum  = `"sha256":"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"`
	written  = `{"path":"/srv/in/a.bin","type":"file","size":0,"modified_at":"2026-12-07T10:15:00Z",` + goodSum + `}`
	checksum = `{"path":"/srv/in/a.bin","size":0,` + goodSum + `}`
	onFile   = "?path=%2Fvar%2Flog%2Ftests%2Fa.log"
)

// apiError is an error body with the given code.
func apiError(code string) string {
	return `{"error":{"code":"` + code + `","message":"x"}}`
}

// checkStreamExample runs the check for streams on a made-up response.
func checkStreamExample(t *testing.T, method, path string, status int, contentType string) error {
	t.Helper()
	api, err := loadAPIDocument()
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest(method, "http://127.0.0.1:50123"+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	return api.checkStream(request, status, contentType)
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
		"start from a page":  {http.MethodPost, "/v1/processes", 403, jsonHeader(), apiError("origin_not_allowed")},
		"start not as JSON":  {http.MethodPost, "/v1/processes", 415, jsonHeader(), apiError("unsupported_media_type")},
		"read by other name": {http.MethodGet, "/v1/agent", 403, jsonHeader(), apiError("host_not_allowed")},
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

		"file":                 {http.MethodGet, "/v1/files/stat" + onFile, 200, jsonHeader(), goodFile},
		"file on Windows":      {http.MethodGet, "/v1/files/stat" + onFile, 200, jsonHeader(), strings.Replace(goodFile, `,"mode":"0644"`, ``, 1)},
		"no file":              {http.MethodGet, "/v1/files/stat" + onFile, 404, jsonHeader(), apiError("file_not_found")},
		"file not allowed":     {http.MethodGet, "/v1/files/stat" + onFile, 403, jsonHeader(), apiError("permission_denied")},
		"listing":              {http.MethodGet, "/v1/files/list" + onFile + "&recursive=true", 200, jsonHeader(), `{"entries":[` + goodFile + `,{"path":"/d","type":"directory","size":0,"modified_at":"2026-12-07T10:15:00Z","error":"permission denied"}]}`},
		"empty listing":        {http.MethodGet, "/v1/files/list" + onFile, 200, jsonHeader(), `{"entries":[]}`},
		"listing of a file":    {http.MethodGet, "/v1/files/list" + onFile, 409, jsonHeader(), apiError("not_a_directory")},
		"checksum":             {http.MethodGet, "/v1/files/checksum" + onFile, 200, jsonHeader(), checksum},
		"file created":         {http.MethodPut, "/v1/files/content" + onFile, 201, jsonHeader(), written},
		"file replaced":        {http.MethodPut, "/v1/files/content" + onFile, 200, jsonHeader(), written},
		"content of no file":   {http.MethodGet, "/v1/files/content" + onFile, 404, jsonHeader(), apiError("file_not_found")},
		"content of directory": {http.MethodGet, "/v1/files/content" + onFile, 409, jsonHeader(), apiError("not_a_file")},
		"offset past the file": {http.MethodGet, "/v1/files/content" + onFile + "&offset=99", 416, jsonHeader(), apiError("offset_out_of_range")},
		"directory created":    {http.MethodPost, "/v1/files/mkdir" + onFile, 201, jsonHeader(), strings.Replace(goodFile, `"file"`, `"directory"`, 1)},
		"directory was there":  {http.MethodPost, "/v1/files/mkdir" + onFile, 200, jsonHeader(), strings.Replace(goodFile, `"file"`, `"directory"`, 1)},
		"file removed":         {http.MethodDelete, "/v1/files" + onFile, 204, http.Header{}, ``},
		"directory not empty":  {http.MethodDelete, "/v1/files" + onFile, 409, jsonHeader(), apiError("directory_not_empty")},
		"archive of no file":   {http.MethodGet, "/v1/files/archive" + onFile, 404, jsonHeader(), apiError("file_not_found")},
		"follow refused":       {http.MethodGet, "/v1/follow" + onFile + "&cursor=x", 400, jsonHeader(), apiError("invalid_cursor")},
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
		"missing instance ID":          {http.MethodGet, "/v1/agent", 200, jsonHeader(), agent(replace(`"instance_id":"instance-a",`, ``)), `property "instance_id" is missing`},
		"empty instance ID":            {http.MethodGet, "/v1/agent", 200, jsonHeader(), agent(replace(`instance-a`, ``)), `minimum string length is 1`},
		"missing containment":          {http.MethodGet, "/v1/agent", 200, jsonHeader(), agent(replace(`"process_containment":"process_group",`, ``)), `property "process_containment" is missing`},
		"missing readiness":            {http.MethodGet, "/v1/agent", 200, jsonHeader(), agent(replace(`"process_containment_available":true,`, ``)), `property "process_containment_available" is missing`},
		"missing cleanup readiness":    {http.MethodGet, "/v1/agent", 200, jsonHeader(), agent(replace(`"process_cleanup_ready":true,`, ``)), `property "process_cleanup_ready" is missing`},
		"unknown containment":          {http.MethodGet, "/v1/agent", 200, jsonHeader(), agent(replace(`"process_group"`, `"other"`)), `not one of the allowed values`},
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

		"file of an unknown type":     {http.MethodGet, "/v1/files/stat" + onFile, 200, jsonHeader(), strings.Replace(goodFile, `"type":"file"`, `"type":"socket"`, 1), `not one of the allowed values`},
		"file without its time":       {http.MethodGet, "/v1/files/stat" + onFile, 200, jsonHeader(), strings.Replace(goodFile, `"modified_at":"2026-12-07T10:15:00.5Z",`, ``, 1), `property "modified_at" is missing`},
		"file with extra property":    {http.MethodGet, "/v1/files/stat" + onFile, 200, jsonHeader(), strings.Replace(goodFile, `"size"`, `"owner":"root","size"`, 1), `property "owner" is unsupported`},
		"mode that is not octal":      {http.MethodGet, "/v1/files/stat" + onFile, 200, jsonHeader(), strings.Replace(goodFile, `"0644"`, `"-rw-r--r--"`, 1), `doesn't match the regular expression`},
		"listing as a bare array":     {http.MethodGet, "/v1/files/list" + onFile, 200, jsonHeader(), `[` + goodFile + `]`, `value must be an object`},
		"listing with a wrong entry":  {http.MethodGet, "/v1/files/list" + onFile, 200, jsonHeader(), `{"entries":[{"path":"/d"}]}`, `property "type" is missing`},
		"checksum in upper case":      {http.MethodGet, "/v1/files/checksum" + onFile, 200, jsonHeader(), strings.ToUpper(checksum), `is unsupported`},
		"checksum that is too short":  {http.MethodGet, "/v1/files/checksum" + onFile, 200, jsonHeader(), strings.Replace(checksum, `e3b0`, ``, 1), `doesn't match the regular expression`},
		"upload without its checksum": {http.MethodPut, "/v1/files/content" + onFile, 201, jsonHeader(), strings.Replace(written, `,`+goodSum, ``, 1), `property "sha256" is missing`},
		"upload answered 202":         {http.MethodPut, "/v1/files/content" + onFile, 202, jsonHeader(), written, `status is not supported`},
		"content sent as JSON":        {http.MethodGet, "/v1/files/content" + onFile, 200, jsonHeader(), `"bytes"`, `Content-Type has unexpected value`},
		"file removal with a body":    {http.MethodDelete, "/v1/files" + onFile, 204, jsonHeader(), goodFile, `without a body`},
		"file removal answered 200":   {http.MethodDelete, "/v1/files" + onFile, 200, jsonHeader(), ``, `status is not supported`},
		"mkdir answered 204":          {http.MethodPost, "/v1/files/mkdir" + onFile, 204, http.Header{}, ``, `status is not supported`},
		"stat with another method":    {http.MethodDelete, "/v1/files/stat" + onFile, 204, http.Header{}, ``, `no Allow header`},
		"move is not documented":      {http.MethodPost, "/v1/files/move" + onFile, 200, jsonHeader(), goodFile, `status must be 404`},
		"follow answered with JSON":   {http.MethodGet, "/v1/follow" + onFile, 200, jsonHeader(), `{"event":"cursor","cursor":"x"}`, `Content-Type has unexpected value`},
		"follow refused with 404":     {http.MethodGet, "/v1/follow" + onFile, 404, jsonHeader(), apiError("file_not_found"), `status is not supported`},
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

// Captured output, the content of a file, an archive and a follow response
// are streams, which the transport hands on unread. The document must still
// say that the operation answers with that kind of stream.
func TestCheckOfStreams(t *testing.T) {
	covers(t, "QA-1", "ADR 0022")
	documented := []struct {
		path        string
		status      int
		contentType string
	}{
		{onePath + "/stdout", 200, byteStream},
		{onePath + "/stderr?follow=true&heartbeat_seconds=1", 200, outputStream},
		{onePath + "/stderr?follow=true&offset=5", 200, byteStream},
		{"/v1/files/content" + onFile, 200, byteStream},
		{"/v1/files/content" + onFile, 206, byteStream},
		{"/v1/files/archive" + onFile, 200, tarStream},
		{"/v1/follow" + onFile, 200, followStream},
	}
	for _, tc := range documented {
		if err := checkStreamExample(t, http.MethodGet, tc.path, tc.status, tc.contentType); err != nil {
			t.Errorf("a documented stream on %s was refused: %v", tc.path, err)
		}
	}
	cases := map[string]struct {
		method, path string
		status       int
		contentType  string
		want         string
	}{
		"unsolicited frames":             {http.MethodGet, onePath + "/stdout?follow=true", 200, outputStream, "requested output mode"},
		"framing missing":                {http.MethodGet, onePath + "/stderr?follow=true&heartbeat_seconds=1", 200, byteStream, "requested output mode"},
		"frames without follow":          {http.MethodGet, onePath + "/stdout?heartbeat_seconds=1", 200, outputStream, "requested output mode"},
		"where the document has JSON":    {http.MethodGet, "/v1/agent", 200, byteStream, `describes no application/octet-stream`},
		"with an undocumented status":    {http.MethodGet, onePath + "/stdout", 206, byteStream, `status is not supported`},
		"as an error":                    {http.MethodGet, onePath + "/stdout", 404, byteStream, `describes no application/octet-stream`},
		"on an unknown path":             {http.MethodGet, onePath + "/stdin", 200, byteStream, `matches no documented operation`},
		"with an undocumented method":    {http.MethodPut, onePath + "/stdout", 200, byteStream, `matches no documented operation`},
		"on the process, not its output": {http.MethodGet, onePath, 200, byteStream, `describes no application/octet-stream`},
		"an archive sent as plain bytes": {http.MethodGet, "/v1/files/archive" + onFile, 200, byteStream, `describes no application/octet-stream`},
		"content sent as an archive":     {http.MethodGet, "/v1/files/content" + onFile, 200, tarStream, `describes no application/x-tar`},
		"part of an archive":             {http.MethodGet, "/v1/files/archive" + onFile, 206, tarStream, `status is not supported`},
		"frames where a file belongs":    {http.MethodGet, "/v1/files/content" + onFile, 200, followStream, `describes no application/vnd.remote-agent.follow`},
		"an upload answered with bytes":  {http.MethodPut, "/v1/files/content" + onFile, 200, byteStream, `describes no application/octet-stream`},
		"a listing sent as a stream":     {http.MethodGet, "/v1/files/list" + onFile, 200, byteStream, `describes no application/octet-stream`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			err := checkStreamExample(t, tc.method, tc.path, tc.status, tc.contentType)
			if err == nil {
				t.Fatal("the check accepted a stream that the document does not describe")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("refused for another reason than %q: %v", tc.want, err)
			}
		})
	}
}

// The lines of a follow response are checked one by one.
func TestCheckOfFollowFrames(t *testing.T) {
	covers(t, "QA-1", "ADR 0022", "ADR 0033")
	api, err := loadAPIDocument()
	if err != nil {
		t.Fatal(err)
	}
	documented := map[string]int{
		`{"event":"found","file":1,"path":"/var/log/a.log","offset":0}`: 0,
		`{"event":"data","file":1,"offset":10,"len":5}`:                 5,
		`{"event":"renamed","file":1,"path":"/var/log/a.log.1"}`:        0,
		`{"event":"rotated","file":1,"offset":15}`:                      0,
		`{"event":"truncated","file":2}`:                                0,
		`{"event":"removed","file":2,"offset":4}`:                       0,
		`{"event":"lost","path":"/var/log/b.log","offset":7}`:           0,
		`{"event":"error","path":"/var/log/c.log","message":"denied"}`:  0,
		`{"event":"cursor","cursor":"eJyrVg"}`:                          0,
	}
	for line, want := range documented {
		following, err := api.checkFrame(followStream, []byte(line), 0)
		if err != nil || following != want {
			t.Errorf("%s: %d bytes announced (%v), want %d and no error", line, following, err, want)
		}
	}
	refused := map[string]string{
		`{"event":"opened","file":1}`:                       `not one of the allowed values`,
		`{"file":1,"offset":3}`:                             `property "event" is missing`,
		`{"event":"found","file":0,"path":"/a","offset":0}`: `number must be at least 1`,
		`{"event":"found","file":1,"name":"/a","offset":0}`: `property "name" is unsupported`,
		`{"event":"data","file":1,"offset":-1,"len":5}`:     `number must be at least 0`,
		`{"event":"data","file":1,"offset":0}`:              `only a data frame carries bytes`,
		`{"event":"data","file":1,"offset":0,"len":"5"}`:    `value must be an integer`,
		`{"event":"removed","file":1,"offset":4,"len":4}`:   `only a data frame carries bytes`,
		`{"event":"cursor","cursor":""}`:                    `minimum string length is 1`,
		`event: cursor`:                                     `the line is not JSON`,
		`[{"event":"cursor","cursor":"x"}]`:                 `value must be an object`,
	}
	for line, want := range refused {
		_, err := api.checkFrame(followStream, []byte(line), 0)
		if err == nil {
			t.Errorf("%s: the check accepted a frame that does not match the document", line)
			continue
		}
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%s: refused for another reason than %q: %v", line, want, err)
		}
	}
}

func TestCheckOfOutputFrames(t *testing.T) {
	covers(t, "QA-1", "ADR 0022", "ADR 0046")
	api, err := loadAPIDocument()
	if err != nil {
		t.Fatal(err)
	}
	for line, want := range map[string]int{`{"event":"data","offset":0,"len":65536}`: 65536, `{"event":"heartbeat"}`: 0} {
		if n, err := api.checkFrame(outputStream, []byte(line), 0); err != nil || n != want {
			t.Errorf("%s: got %d (%v), want %d", line, n, err, want)
		}
	}
	for _, line := range []string{
		`{"event":"data","len":1}`, `{"event":"data","offset":1,"len":1}`, `{"event":"data","offset":0}`,
		`{"event":"data","offset":0,"len":65537}`, `{"event":"data","offset":0,"len":1,"file":1}`,
		`{"event":"heartbeat","offset":0}`, `{"event":"heartbeat","extra":1}`, `{"event":"cursor"}`,
	} {
		if _, err := api.checkFrame(outputStream, []byte(line), 0); err == nil {
			t.Errorf("accepted %s", line)
		}
	}
}
