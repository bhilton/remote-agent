package acceptance

import (
	"net/http"
	"strings"
	"testing"
)

const (
	goodAgent = `{"version":"1.5.0","os":"linux","arch":"amd64","started_at":"2026-12-07T10:15:00.123Z","developer_mode":true}`
	notFound  = `{"error":{"code":"not_found","message":"no such endpoint"}}`
	wrongVerb = `{"error":{"code":"method_not_allowed","message":"not supported"}}`
)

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
