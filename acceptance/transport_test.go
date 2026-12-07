package acceptance

import (
	"bytes"
	"io"
	"net/http"
	"testing"
)

// checkedTransport sends requests and checks every response against
// api/openapi.yaml. A response that differs fails the case that caused it.
//
// It reads the whole body before it returns the response. An endpoint that
// streams, such as a followed log, will need a transport that checks only
// the status and headers.
type checkedTransport struct {
	report failureReporter
	api    *apiDocument
	next   http.RoundTripper
}

// failureReporter is the part of testing.T that the transport uses.
type failureReporter interface {
	Errorf(format string, args ...any)
}

// newCheckedTransport returns the transport that every request of the suite
// goes through: the client package and the cases' own requests both use it.
func newCheckedTransport(t *testing.T) http.RoundTripper {
	t.Helper()
	api, err := loadAPIDocument()
	if err != nil {
		t.Fatalf("loading the API description: %v", err)
	}
	return &checkedTransport{report: t, api: api, next: http.DefaultTransport}
}

// RoundTrip implements http.RoundTripper.
func (c *checkedTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := c.next.RoundTrip(request)
	if err != nil {
		return nil, err
	}
	body, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if err != nil {
		return nil, err
	}
	response.Body = io.NopCloser(bytes.NewReader(body))
	if err := c.api.check(request, response.StatusCode, response.Header, body); err != nil {
		c.report.Errorf("%s %s: the response (status %d, body %q) does not match api/openapi.yaml: %v",
			request.Method, request.URL.Path, response.StatusCode, body, err)
	}
	return response, nil
}
