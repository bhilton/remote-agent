package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"
)

// seenRequest is what a test server received.
type seenRequest struct {
	method, path, query, body, accept, contentType string
}

// serverRecording starts a test server that answers every request with the
// given status and body and reports what it received.
func serverRecording(t *testing.T, status int, body string) (*Client, <-chan seenRequest) {
	t.Helper()
	seen := make(chan seenRequest, 10)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received, _ := io.ReadAll(r.Body)
		seen <- seenRequest{r.Method, r.URL.Path, r.URL.RawQuery, string(received), r.Header.Get("Accept"), r.Header.Get("Content-Type")}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	c, err := New(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	return c, seen
}

const finishedProcess = `{"id":"01ARYZ6S410000000000000000","request_id":"r-1","state":"finished","outcome":"exited","cleanup":"unconfirmed","exit_code":3,
	"accepted_at":"2026-12-07T10:15:00Z","started_at":"2026-12-07T10:15:00.02Z","finished_at":"2026-12-07T10:15:03Z","pid":4312,
	"argv":["prog","a b"],"capture":{"stdout":"file","stderr":"stdout"},"labels":{"task":"7"},"stdout":{"size":12},"added_later":true}`

func TestStartProcess(t *testing.T) {
	for status, wantCreated := range map[int]bool{http.StatusCreated: true, http.StatusOK: false} {
		c, seen := serverRecording(t, status, finishedProcess)
		p, created, err := c.StartProcess(context.Background(), StartRequest{
			ExpectedInstanceID: "original",
			RequestID:          "r-1",
			Argv:               []string{"prog", "a b"},
			Env:                map[string]string{"A": "1"},
			Capture:            &Capture{Stderr: CaptureStdout},
			Labels:             map[string]string{"task": "7"},

			TimeoutSeconds:   90,
			GraceSeconds:     Seconds(0),
			LeftoverChildren: LeftoverKeep,
		}, ProcessOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if created != wantCreated {
			t.Errorf("status %d: created = %v, want %v", status, created, wantCreated)
		}
		if p.ID != "01ARYZ6S410000000000000000" || p.State != StateFinished || p.Outcome != OutcomeExited || p.Cleanup != CleanupUnconfirmed || p.ExitCode == nil || *p.ExitCode != 3 {
			t.Errorf("got %+v", p)
		}
		if p.Stdout == nil || p.Stdout.Size != 12 || p.Stderr != nil || p.Labels["task"] != "7" || p.PID != 4312 {
			t.Errorf("got %+v", p)
		}
		if want := time.Date(2026, 12, 7, 10, 15, 3, 0, time.UTC); p.FinishedAt == nil || !p.FinishedAt.Equal(want) {
			t.Errorf("FinishedAt = %v, want %v", p.FinishedAt, want)
		}

		request := <-seen
		if request.method != http.MethodPost || request.path != "/v1/processes" || request.query != "" || request.contentType != "application/json" {
			t.Errorf("the request was %+v", request)
		}
		// Only what the caller set is sent. The agent refuses fields it does
		// not know, and an empty value is not the same as none to it.
		var sent map[string]any
		if err := json.Unmarshal([]byte(request.body), &sent); err != nil {
			t.Fatal(err)
		}
		want := map[string]any{
			"expected_instance_id": "original",
			"request_id":           "r-1",
			"argv":                 []any{"prog", "a b"},
			"env":                  map[string]any{"A": "1"},
			"capture":              map[string]any{"stderr": "stdout"},
			"labels":               map[string]any{"task": "7"},
			// A grace period of zero is sent: it is not the default.
			"timeout_seconds":   float64(90),
			"grace_seconds":     float64(0),
			"leftover_children": "keep",
		}
		if !reflect.DeepEqual(sent, want) {
			t.Errorf("the body was %s, want %v", request.body, want)
		}
	}
}

// A request that sets no deadline, grace period or policy for leftover
// processes sends none, so that the agent applies its defaults and an agent
// that does not know the fields is not sent them.
func TestStartProcessLeavesOutWhatIsNotSet(t *testing.T) {
	c, seen := serverRecording(t, http.StatusCreated, finishedProcess)
	if _, _, err := c.StartProcess(context.Background(), StartRequest{Argv: []string{"prog"}}, ProcessOptions{}); err != nil {
		t.Fatal(err)
	}
	// Even an empty identity must reach older agents so they reject the
	// unknown field instead of executing an unguarded request.
	if request := <-seen; request.body != `{"expected_instance_id":"","argv":["prog"]}` {
		t.Errorf("the body was %s", request.body)
	}
}

const stoppedProcess = `{"id":"01ARYZ6S410000000000000000","state":"finished","outcome":"timed_out",
	"accepted_at":"2026-12-07T10:15:00Z","capture":{"stdout":"file","stderr":"file"},"labels":{},
	"timeout_seconds":90,"grace_seconds":5,"leftover_children":"keep","leftover_children_stopped":2,
	"stop":{"reason":"timeout","requested_at":"2026-12-07T10:16:30Z","forced":true}}`

func TestStopProcess(t *testing.T) {
	for status, wantRequested := range map[int]bool{http.StatusAccepted: true, http.StatusOK: false} {
		c, seen := serverRecording(t, status, stoppedProcess)
		p, requested, err := c.StopProcess(context.Background(), "a/b")
		if err != nil {
			t.Fatal(err)
		}
		if requested != wantRequested {
			t.Errorf("status %d: requested = %v, want %v", status, requested, wantRequested)
		}
		if p.Outcome != OutcomeTimedOut || p.ExitCode != nil || p.TimeoutSeconds != 90 || p.GraceSeconds != 5 ||
			p.LeftoverChildren != LeftoverKeep || p.LeftoverChildrenStopped != 2 {
			t.Errorf("got %+v", p)
		}
		want := Stop{Reason: StopReasonTimeout, RequestedAt: time.Date(2026, 12, 7, 10, 16, 30, 0, time.UTC), Forced: true}
		if p.Stop == nil || *p.Stop != want {
			t.Errorf("Stop = %+v, want %+v", p.Stop, want)
		}
		// The request has no parameters and so no body.
		request := <-seen
		if request.method != http.MethodPost || request.path != "/v1/processes/a/b/stop" || request.query != "" || request.body != "" {
			t.Errorf("the request was %+v", request)
		}
	}
}

func TestProcessReportsWhyItWasInterrupted(t *testing.T) {
	c, _ := serverRecording(t, http.StatusOK, `{"id":"X","state":"finished","outcome":"interrupted","interrupt_reason":"reboot"}`)
	p, err := c.Process(context.Background(), "X", ProcessOptions{})
	if err != nil || p.Outcome != OutcomeInterrupted || p.InterruptReason != InterruptReboot || p.Stop != nil {
		t.Errorf("Process = %+v, %v", p, err)
	}
}

func TestDeleteProcess(t *testing.T) {
	c, seen := serverRecording(t, http.StatusNoContent, "")
	if err := c.DeleteProcess(context.Background(), "X"); err != nil {
		t.Fatal(err)
	}
	if request := <-seen; request.method != http.MethodDelete || request.path != "/v1/processes/X" || request.query != "" || request.body != "" {
		t.Errorf("the request was %+v", request)
	}

	c, _ = serverRecording(t, http.StatusConflict, `{"error":{"code":"process_not_finished","message":"still running"}}`)
	err := c.DeleteProcess(context.Background(), "X")
	var refused *Error
	if !errors.As(err, &refused) || refused.Code != "process_not_finished" || refused.StatusCode != http.StatusConflict {
		t.Errorf("error = %v, want the agent's process_not_finished", err)
	}
}

func TestStartProcessReportsARefusal(t *testing.T) {
	c, _ := serverRecording(t, http.StatusConflict, `{"error":{"code":"request_id_reused","message":"used before"}}`)
	_, _, err := c.StartProcess(context.Background(), StartRequest{RequestID: "r-1", Script: "echo"}, ProcessOptions{})
	var refused *Error
	if !errors.As(err, &refused) || refused.Code != "request_id_reused" || refused.StatusCode != http.StatusConflict {
		t.Errorf("error = %v, want the agent's request_id_reused", err)
	}
}

// serverOfPages starts a test server that answers GET /v1/processes with
// the page it has for the "after" of the request, and reports each "after"
// it was asked for.
func serverOfPages(t *testing.T, pages map[string]string) (*Client, <-chan string) {
	t.Helper()
	asked := make(chan string, 10)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		after := r.URL.Query().Get("after")
		// Never wait for room: a client that asks without end must show as
		// a failed test, not as a handler that blocks and a run that hangs.
		select {
		case asked <- after:
		default:
		}
		_, _ = w.Write([]byte(pages[after]))
	}))
	t.Cleanup(server.Close)
	c, err := New(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	return c, asked
}

func processWithID(id string) string {
	return `{"id":"` + id + `","state":"finished","accepted_at":"2026-12-07T10:15:00Z"}`
}

func TestProcessPage(t *testing.T) {
	c, seen := serverRecording(t, http.StatusOK, `{"processes":[`+finishedProcess+`],"next":"01ARYZ6S410000000000000000"}`)
	page, err := c.ProcessPage(context.Background(), ProcessPageOptions{
		Filter: ProcessFilter{State: StateFinished},
		Limit:  5,
		After:  "01ARYZ6S400000000000000000",
	})
	if err != nil || len(page.Processes) != 1 || page.Next != "01ARYZ6S410000000000000000" {
		t.Fatalf("ProcessPage = %+v, %v", page, err)
	}
	if request := <-seen; request.query != "after=01ARYZ6S400000000000000000&limit=5&state=finished" {
		t.Errorf("the query was %q", request.query)
	}

	// Without a limit and a position the client sends neither, and the
	// agent applies its own.
	c, seen = serverRecording(t, http.StatusOK, `{"processes":[]}`)
	page, err = c.ProcessPage(context.Background(), ProcessPageOptions{})
	if err != nil || len(page.Processes) != 0 || page.Next != "" {
		t.Fatalf("ProcessPage = %+v, %v", page, err)
	}
	if request := <-seen; request.query != "" {
		t.Errorf("empty options sent the query %q", request.query)
	}
}

// Processes goes on for as long as a page names a next one, also past a
// page that holds no process: only a page without "next" ends the list.
func TestProcessesWalksEveryPage(t *testing.T) {
	const first, second, third = "01ARYZ6S410000000000000001", "01ARYZ6S410000000000000002", "01ARYZ6S410000000000000003"
	c, asked := serverOfPages(t, map[string]string{
		"":     `{"processes":[` + processWithID(first) + `],"next":"` + first + `"}`,
		first:  `{"processes":[],"next":"` + second + `"}`,
		second: `{"processes":[` + processWithID(third) + `]}`,
	})
	list, err := c.Processes(context.Background(), ProcessFilter{})
	if err != nil || len(list) != 2 || list[0].ID != first || list[1].ID != third {
		t.Fatalf("Processes = %+v, %v, want the processes of the first and the last page", list, err)
	}
	for _, want := range []string{"", first, second} {
		if got := <-asked; got != want {
			t.Errorf("a request continued after %q, want %q", got, want)
		}
	}
}

// An agent that names a next page which is not further on would keep
// Processes asking for ever. The client gives up instead.
func TestProcessesRefusesAPositionThatDoesNotMoveOn(t *testing.T) {
	const first = "01ARYZ6S410000000000000001"
	stuck := `{"processes":[],"next":"` + first + `"}`
	c, asked := serverOfPages(t, map[string]string{"": stuck, first: stuck})
	// The deadline ends the call if the client does not give up by itself.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	list, err := c.Processes(ctx, ProcessFilter{})
	if err == nil {
		t.Fatalf("Processes = %+v, want an error", list)
	}
	if len(asked) != 2 {
		t.Errorf("the client sent %d requests, want 2", len(asked))
	}
}

func TestProcesses(t *testing.T) {
	c, seen := serverRecording(t, http.StatusOK, `{"processes":[`+finishedProcess+`,`+finishedProcess+`]}`)
	list, err := c.Processes(context.Background(), ProcessFilter{State: StateRunning, Labels: map[string]string{"task": "a=b&c"}})
	if err != nil || len(list) != 2 || list[1].ID != "01ARYZ6S410000000000000000" {
		t.Fatalf("Processes = %+v, %v", list, err)
	}
	request := <-seen
	if request.method != http.MethodGet || request.path != "/v1/processes" {
		t.Errorf("the request was %+v", request)
	}
	// The label value is escaped, so that its "&" does not start another
	// parameter. Processes asks for the largest pages, to send few requests.
	if want := "label=task%3Da%3Db%26c&limit=1000&state=running"; request.query != want {
		t.Errorf("the query was %q, want %q", request.query, want)
	}

	c, seen = serverRecording(t, http.StatusOK, `{"processes":[]}`)
	if list, err := c.Processes(context.Background(), ProcessFilter{}); err != nil || list == nil || len(list) != 0 {
		t.Errorf("Processes = %#v, %v, want an empty list that is not nil", list, err)
	}
	if request := <-seen; request.query != "limit=1000" {
		t.Errorf("an empty filter sent the query %q", request.query)
	}
}

func TestProcessOptions(t *testing.T) {
	c, seen := serverRecording(t, http.StatusOK, finishedProcess)
	if p, err := c.Process(context.Background(), "01ARYZ6S410000000000000000", ProcessOptions{}); err != nil || p.RequestID != "r-1" {
		t.Fatalf("Process = %+v, %v", p, err)
	}
	if request := <-seen; request.path != "/v1/processes/01ARYZ6S410000000000000000" || request.query != "" {
		t.Errorf("the request was %+v", request)
	}

	// The agent takes whole seconds. A timeout is rounded up, so that the
	// agent never answers before the caller's own timeout.
	for timeout, want := range map[time.Duration]string{
		0:                       "wait=finished",
		time.Millisecond:        "timeout=1&wait=finished",
		time.Second:             "timeout=1&wait=finished",
		1500 * time.Millisecond: "timeout=2&wait=finished",
		time.Hour:               "timeout=3600&wait=finished",
	} {
		if _, err := c.Process(context.Background(), "01ARYZ6S410000000000000000", ProcessOptions{Wait: true, WaitTimeout: timeout}); err != nil {
			t.Fatal(err)
		}
		if request := <-seen; request.query != want || request.path != "/v1/processes/01ARYZ6S410000000000000000" {
			t.Errorf("a wait of %s sent %q to %s, want %q", timeout, request.query, request.path, want)
		}
	}
}

// An ID is one path segment whatever it holds, so a wrong ID cannot reach
// another endpoint.
func TestProcessIDIsEscaped(t *testing.T) {
	c, seen := serverRecording(t, http.StatusNotFound, `{"error":{"code":"process_not_found","message":"no such process"}}`)
	_, err := c.Process(context.Background(), "a/b?c", ProcessOptions{})
	var refused *Error
	if !errors.As(err, &refused) || refused.Code != "process_not_found" {
		t.Errorf("error = %v, want the agent's process_not_found", err)
	}
	if request := <-seen; request.path != "/v1/processes/a/b?c" || request.query != "" {
		// The server reports the path decoded: the "?" is part of it.
		t.Errorf("the request was %+v", request)
	}
}

func TestProcessOutput(t *testing.T) {
	cases := map[string]struct {
		stream Stream
		opts   OutputOptions
		path   string
		query  string
	}{
		"whole":    {Stdout, OutputOptions{}, "/v1/processes/X/stdout", ""},
		"offset":   {Stderr, OutputOptions{Offset: 4096}, "/v1/processes/X/stderr", "offset=4096"},
		"followed": {Stdout, OutputOptions{Offset: 7, Follow: true}, "/v1/processes/X/stdout", "follow=true&offset=7"},
	}
	for name, tc := range cases {
		c, seen := serverRecording(t, http.StatusOK, "captured \x00 bytes")
		output, err := c.ProcessOutput(context.Background(), "X", tc.stream, tc.opts)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(output)
		_ = output.Close()
		if err != nil || string(data) != "captured \x00 bytes" {
			t.Errorf("%s: read %q, %v", name, data, err)
		}
		if request := <-seen; request.path != tc.path || request.query != tc.query || request.method != http.MethodGet {
			t.Errorf("%s: the request was %+v", name, request)
		}
	}
}

func TestProcessOutputReportsARefusal(t *testing.T) {
	c, _ := serverRecording(t, http.StatusRequestedRangeNotSatisfiable, `{"error":{"code":"offset_out_of_range","message":"past the end"}}`)
	output, err := c.ProcessOutput(context.Background(), "X", Stdout, OutputOptions{Offset: 99})
	var refused *Error
	if output != nil || !errors.As(err, &refused) || refused.Code != "offset_out_of_range" {
		t.Errorf("got %v, %v; want the agent's offset_out_of_range and no reader", output, err)
	}
}

// A followed read that the agent cuts off must not look like one that ended
// because the process finished. The caller resumes from the bytes it has.
func TestFollowedOutputThatBreaksOffIsAnError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("the first part"))
		_ = http.NewResponseController(w).Flush()
		// This is how the agent ends a followed read that it cannot finish.
		panic(http.ErrAbortHandler)
	}))
	t.Cleanup(server.Close)
	c, err := New(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	output, err := c.ProcessOutput(context.Background(), "X", Stdout, OutputOptions{Follow: true})
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	data, err := io.ReadAll(output)
	if err == nil {
		t.Error("reading a response that broke off returned no error")
	}
	if string(data) != "the first part" {
		t.Errorf("read %q before the break, want the first part", data)
	}
}

func TestStartProcessOptions(t *testing.T) {
	c, seen := serverRecording(t, http.StatusCreated, finishedProcess)
	for opts, want := range map[ProcessOptions]string{
		{}:                    "",
		{IncludeOutput: true}: "include_output=true",
		{Wait: true}:          "wait=finished",
		{Wait: true, WaitTimeout: time.Second + 1, IncludeOutput: true}: "include_output=true&timeout=2&wait=finished",
	} {
		if _, _, err := c.StartProcess(t.Context(), StartRequest{Script: "echo"}, opts); err != nil {
			t.Fatal(err)
		}
		if got := (<-seen).query; got != want {
			t.Errorf("%+v sent %q, want %q", opts, got, want)
		}
	}
}

func TestInvalidOptionsDoNotStartProcess(t *testing.T) {
	c, seen := serverRecording(t, http.StatusCreated, finishedProcess)
	for _, opts := range []ProcessOptions{
		{WaitTimeout: time.Second},
		{Wait: true, WaitTimeout: -time.Nanosecond},
		{Wait: true, WaitTimeout: time.Hour + 1},
	} {
		if _, _, err := c.StartProcess(t.Context(), StartRequest{Script: "echo"}, opts); err == nil {
			t.Errorf("accepted %+v", opts)
		}
	}
	if len(seen) != 0 {
		t.Errorf("sent %d invalid start requests", len(seen))
	}
}
