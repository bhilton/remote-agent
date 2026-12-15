package acceptance

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// recordingReporter collects the failures a checkedTransport reports.
type recordingReporter struct {
	failures []string
}

func (r *recordingReporter) Errorf(format string, args ...any) {
	r.failures = append(r.failures, fmt.Sprintf(format, args...))
}

func recordingClient(t *testing.T) (*http.Client, *recordingReporter) {
	t.Helper()
	reporter := &recordingReporter{}
	transport := newCheckedTransport(t, nil, time.Minute)
	transport.report = reporter
	client := &http.Client{Transport: transport}
	t.Cleanup(client.CloseIdleConnections)
	return client, reporter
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
	client, reporter := recordingClient(t)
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

// A 400 response alone cannot tell a short body from another request error.
func TestCutShortTransportSendsAnIncompleteUpload(t *testing.T) {
	covers(t, "QA-1", "FILE-1")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Content-Type"); got != "application/octet-stream" {
			t.Errorf("upload Content-Type = %q, want application/octet-stream", got)
		}
		if body, err := io.ReadAll(r.Body); string(body) != "abc" || err != io.ErrUnexpectedEOF {
			t.Errorf("received %q (%v), want abc and unexpected EOF", body, err)
		}
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer server.Close()
	request, err := http.NewRequestWithContext(caseContext(t), http.MethodPut, server.URL, strings.NewReader("abc"))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/octet-stream")
	response, err := (cutShortTransport{missing: 1}).RoundTrip(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
}

var agentWithExtraField = strings.Replace(goodAgent, `"os"`, `"hostname":"x","os"`, 1)

func TestRawResponseMustMatchTheDocument(t *testing.T) {
	covers(t, "QA-1", "ADR 0022")
	request, err := http.NewRequest(http.MethodGet, "http://localhost/v1/agent", nil)
	if err != nil {
		t.Fatal(err)
	}
	raw := "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nConnection: close\r\n\r\n" + agentWithExtraField
	_, err = readRawStatus(bufio.NewReader(strings.NewReader(raw)), request)
	if err == nil || !strings.Contains(err.Error(), `property "hostname" is unsupported`) {
		t.Errorf("got %v, want an error about the undocumented property", err)
	}
}

// The transport is what applies the check to real traffic. This proves that
// a response over the network that breaks the document fails the case, and
// that the case still receives the body.
func TestTransportReportsResponsesThatBreakTheDocument(t *testing.T) {
	covers(t, "QA-1", "ADR 0022")
	received, failures := getThroughTransport(t, agentWithExtraField)
	if received != agentWithExtraField {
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

// streamThroughTransport sends a GET request for path to a server that
// answers with a byte stream in two parts, holding the response open after
// the first until release is closed. It returns the response and what the
// transport reported by the time the response arrived.
func streamThroughTransport(t *testing.T, path string, release <-chan struct{}) (*http.Response, *recordingReporter) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", byteStream)
		_, _ = io.WriteString(w, "first,")
		_ = http.NewResponseController(w).Flush()
		select {
		case <-r.Context().Done():
			return
		case <-release:
			_, _ = io.WriteString(w, "last")
		}
	}))
	t.Cleanup(server.Close)
	client, reporter := recordingClient(t)
	response, err := client.Get(server.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = response.Body.Close() })
	return response, reporter
}

// Early failure can close the body before the case releases the server.
// The handler must still return so server.Close can finish cleanup.
func TestTransportClosesHeldStream(t *testing.T) {
	covers(t, "QA-1", "ADR 0022")
	response, _ := streamThroughTransport(t, onePath+"/stdout?follow=true", nil)
	if err := response.Body.Close(); err != nil {
		t.Fatal(err)
	}
}

// Followed output stays open for as long as the process runs. A transport
// that read the body to its end before handing on the response would hold
// back every byte until then, and no case could watch output arrive.
func TestTransportHandsOnByteStreamsAsTheyArrive(t *testing.T) {
	covers(t, "QA-1", "ADR 0022")
	release := make(chan struct{})
	// The response arrives while the server still holds it open.
	response, reporter := streamThroughTransport(t, "/v1/processes/01ARYZ6S410000000000000000/stdout?follow=true", release)
	first := make([]byte, len("first,"))
	if _, err := io.ReadFull(response.Body, first); err != nil || string(first) != "first," {
		t.Fatalf("read %q (%v) while the response is open, want the first part", first, err)
	}
	close(release)
	rest, err := io.ReadAll(response.Body)
	if err != nil || string(rest) != "last" {
		t.Errorf("read %q (%v) after the first part, want the rest", rest, err)
	}
	if len(reporter.failures) != 0 {
		t.Errorf("a documented byte stream was reported: %q", reporter.failures)
	}
}

func TestTransportReportsByteStreamsTheDocumentDoesNotDescribe(t *testing.T) {
	covers(t, "QA-1", "ADR 0022")
	release := make(chan struct{})
	close(release)
	response, reporter := streamThroughTransport(t, "/v1/agent", release)
	if received, err := io.ReadAll(response.Body); err != nil || string(received) != "first,last" {
		t.Errorf("the caller received %q (%v), want the body unchanged", received, err)
	}
	if len(reporter.failures) != 1 || !strings.Contains(reporter.failures[0], "describes no application/octet-stream") {
		t.Errorf("failures = %q, want one about the byte stream", reporter.failures)
	}
}

// framesThroughTransport reads a framed response with the given body through
// a checkedTransport, a few bytes at a time, and returns what the caller
// received and what the transport reported.
func framesThroughTransport(t *testing.T, path, media, body string) (received string, failures []string) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", media)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)
	client, reporter := recordingClient(t)
	response, err := client.Get(server.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	// Reads of three bytes put the ends of lines and of data at every place
	// within a read.
	var all []byte
	part := make([]byte, 3)
	for {
		n, err := response.Body.Read(part)
		all = append(all, part[:n]...)
		if err != nil {
			break
		}
	}
	return string(all), reporter.failures
}

const followFrames = `{"event":"found","file":1,"path":"/var/log/a.log","offset":0}` + "\n" +
	`{"event":"data","file":1,"offset":0,"len":14}` + "\n" +
	"{not a frame}\n" +
	`{"event":"cursor","cursor":"abc"}` + "\n"

// The bytes of a file are not frames, whatever they look like: the check
// must pass over exactly as many as the data frame announces.
func TestTransportChecksFollowFramesAndPassesOverData(t *testing.T) {
	covers(t, "QA-1", "ADR 0022", "ADR 0033")
	received, failures := framesThroughTransport(t, "/v1/follow?path=%2Fvar%2Flog%2Fa.log", followStream, followFrames)
	if received != followFrames || len(failures) != 0 {
		t.Errorf("received %q with failures %q, want the body and no failure", received, failures)
	}
}

func TestTransportReportsFollowFramesThatBreakTheDocument(t *testing.T) {
	covers(t, "QA-1", "ADR 0022", "ADR 0033")
	wrong := strings.Replace(followFrames, `"path"`, `"name"`, 1)
	received, failures := framesThroughTransport(t, "/v1/follow?path=%2Fvar%2Flog%2Fa.log", followStream, wrong)
	if received != wrong {
		t.Errorf("the caller received %q, want the body unchanged", received)
	}
	if len(failures) != 1 || !strings.Contains(failures[0], `property "name" is unsupported`) {
		t.Errorf("failures = %q, want one about the undocumented property", failures)
	}
}

func TestTransportChecksOutputFrames(t *testing.T) {
	covers(t, "QA-1", "ADR 0022", "ADR 0046")
	path := onePath + "/stderr?offset=7&follow=true&heartbeat_seconds=5"
	prefix := `{"event":"data","offset":7,"len":2}` + "\n\x00\n" + `{"event":"heartbeat"}` + "\n"
	for suffix, want := range map[string]string{
		`{"event":"data","offset":9,"len":1}` + "\nx":          "",
		`{"event":"data","offset":7,"len":1}` + "\nx":          "expected data at offset 9",
		`{"event":"data","offset":9,"len":1,"file":1}` + "\nx": `property "file" is unsupported`,
		`{"event":"data","offset":9,"len":1}` + "\n":           "inside a frame",
		`{"event":"heartbeat"}`:                                "inside a frame",
	} {
		received, failures := framesThroughTransport(t, path, outputStream, prefix+suffix)
		if received != prefix+suffix || (want == "" && len(failures) != 0) || (want != "" && (len(failures) != 1 || !strings.Contains(failures[0], want))) {
			t.Errorf("received %q with failures %q, want %q", received, failures, want)
		}
	}
}
