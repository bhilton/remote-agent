package acceptance

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// recordingReporter collects the failures a checkedTransport reports.
type recordingReporter struct {
	failures []string
}

func (r *recordingReporter) Errorf(format string, args ...any) {
	r.failures = append(r.failures, fmt.Sprintf(format, args...))
}

// getThroughTransport sends GET /v1/agent to a server that answers with body,
// through a checkedTransport, and returns what the caller received and what
// the transport reported.
func getThroughTransport(t *testing.T, body string) (received string, failures []string) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)
	api, err := loadAPIDocument()
	if err != nil {
		t.Fatal(err)
	}
	reporter := &recordingReporter{}
	client := &http.Client{Transport: &checkedTransport{report: reporter, api: api, next: http.DefaultTransport}}
	response, err := client.Get(server.URL + "/v1/agent")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(data), reporter.failures
}

// The transport is what applies the check to real traffic. This proves that
// a response over the network that breaks the document fails the case, and
// that the case still receives the body.
func TestTransportReportsResponsesThatBreakTheDocument(t *testing.T) {
	covers(t, "QA-1", "ADR 0022")
	wrong := strings.Replace(goodAgent, `"os"`, `"hostname":"x","os"`, 1)
	received, failures := getThroughTransport(t, wrong)
	if received != wrong {
		t.Errorf("the caller received %q, want the body unchanged", received)
	}
	if len(failures) != 1 || !strings.Contains(failures[0], `property "hostname" is unsupported`) {
		t.Errorf("failures = %q, want one about the undocumented property", failures)
	}
}

func TestTransportAcceptsDocumentedResponses(t *testing.T) {
	covers(t, "QA-1", "ADR 0022")
	received, failures := getThroughTransport(t, goodAgent)
	if received != goodAgent || len(failures) != 0 {
		t.Errorf("received %q with failures %q, want the body and no failure", received, failures)
	}
}
