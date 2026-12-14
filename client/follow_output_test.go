package client

import (
	"bufio"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const outputMedia = "application/vnd.remote-agent.output"

func TestFollowOutput(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/processes/X/stderr" || r.URL.RawQuery != "follow=true&heartbeat_seconds=15&offset=7" || r.Header.Get("Accept") != outputMedia {
			t.Errorf("unexpected request %s %v", r.URL, r.Header)
		}
		w.Header().Set("Content-Type", outputMedia+"; version=1")
		io.WriteString(w, `{"event":"later","len":2,"offset":44}`+"\n\x00\n"+
			`{"event":"data","offset":7,"len":3,"later":true}`+"\n\xff\n\x00"+
			`{"event":"heartbeat","extra":{}}`+"\n"+
			`{"event":"later"}`+"\n"+
			`{"event":"data","offset":10,"len":1}`+"\nx")
	}))
	defer server.Close()
	c, err := New(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	s, err := c.FollowOutput(t.Context(), "X", Stderr, FollowOutputOptions{Offset: 7})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, want := range []OutputEvent{{OutputData, 7, []byte("\xff\n\x00")}, {Event: OutputHeartbeat}, {OutputData, 10, []byte("x")}} {
		got, err := s.Next()
		if err != nil || got.Event != want.Event || got.Offset != want.Offset || string(got.Data) != string(want.Data) {
			t.Fatalf("got %+v (%v), want %+v", got, err, want)
		}
	}
	if _, err := s.Next(); err != io.EOF {
		t.Fatalf("end: %v", err)
	}
}

// A live response might never send another byte. Reject before reading.
type unreadBody struct {
	t      *testing.T
	closed bool
}

func (b *unreadBody) Read([]byte) (int, error) {
	b.t.Error("read an unexpected response")
	return 0, io.EOF
}
func (b *unreadBody) Close() error { b.closed = true; return nil }

func TestFollowOutputRejectsUnexpectedResponse(t *testing.T) {
	for _, tc := range []struct {
		status int
		media  []string
	}{
		{200, []string{"application/octet-stream"}},
		{200, nil},
		{200, []string{outputMedia + "; bad"}},
		{200, []string{outputMedia, "application/octet-stream"}},
		{206, []string{outputMedia}},
		{201, []string{outputMedia}},
		{500, []string{"application/octet-stream"}},
	} {
		reader := &unreadBody{t: t}

		c, err := New("http://localhost", WithHTTPClient(&http.Client{Transport: roundTripperFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: tc.status, Header: http.Header{"Content-Type": tc.media}, Body: reader}, nil
		})}))
		if err != nil {
			t.Fatal(err)
		}

		s, err := c.FollowOutput(t.Context(), "X", Stdout, FollowOutputOptions{})
		if err == nil || s != nil {
			t.Errorf("%v: got stream %v, error %v", tc, s, err)
		}
		if !reader.closed {
			t.Errorf("%v: response left open", tc)
		}
	}
}

func TestFollowOutputInterrupted(t *testing.T) {
	for _, suffix := range []string{"", `{"event":`, `{"event":"data","offset":0,"len":2}` + "\na"} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", outputMedia)
			io.WriteString(w, `{"event":"heartbeat"}`+"\n"+suffix)
			http.NewResponseController(w).Flush()
			panic(http.ErrAbortHandler)
		}))
		t.Cleanup(server.Close)
		c, err := New(server.URL)
		if err != nil {
			t.Fatal(err)
		}
		s, err := c.FollowOutput(t.Context(), "X", Stdout, FollowOutputOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if e, err := s.Next(); err != nil || e.Event != OutputHeartbeat {
			t.Fatalf("first frame: %+v (%v)", e, err)
		}
		if e, err := s.Next(); err == nil || errors.Is(err, io.EOF) || e != nil {
			t.Fatalf("after %q: %+v (%v)", suffix, e, err)
		}
		s.Close()
	}
}

func TestFollowInterval(t *testing.T) {
	c, seen := serverRecording(t, 200, "")
	stream, err := c.Follow(t.Context(), FollowOptions{Paths: []string{"/a"}, HeartbeatSeconds: 300})
	if err != nil {
		t.Fatal(err)
	}
	stream.Close()
	if got := (<-seen).query; got != "heartbeat_seconds=300&path=%2Fa" {
		t.Errorf("query: %s", got)
	}
}

func TestFollowOutputInvalidFrames(t *testing.T) {
	for _, line := range []string{
		"not JSON", "{}", `{"event":""}`, `{"event":"data","len":1}`, `{"event":"data","offset":null,"len":1}`,
		`{"event":"data","offset":0}`, `{"event":"data","offset":1,"len":1}`, `{"event":"data","offset":-1,"len":1}`,
		`{"event":"data","offset":0,"len":0}`, `{"event":"data","offset":0,"len":65537}`,
		`{"event":"heartbeat","offset":0}`, `{"event":"heartbeat","len":1}`,
		`{"event":"new","len":65537}`, `{"event":"new","len":null}`, `{"event":"new","len":-1}`, `{"event":"new","len":0.5}`,
	} {
		if _, _, err := parseOutputLine([]byte(line), 0); err == nil {
			t.Errorf("accepted %s", line)
		}
	}
	if _, _, err := parseOutputLine([]byte(`{"event":"data","offset":9223372036854775807,"len":1}`), math.MaxInt64); err == nil {
		t.Error("accepted offset overflow")
	}
}

func TestFollowOutputIncomplete(t *testing.T) {
	for _, body := range []string{`{"event":"heartbeat"}`, `{"event":"data","offset":0,"len":1}` + "\n", `{"event":"data","offset":0,"len":2}` + "\nx", `{"event":"new","len":2}` + "\nx"} {
		s := OutputStream{reader: bufio.NewReader(strings.NewReader(body))}
		if e, err := s.Next(); e != nil || !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("%q: %+v (%v)", body, e, err)
		}
	}
	body := strings.Repeat(" ", maxFrameLine) + `{"event":"heartbeat"}` + "\n"
	s := OutputStream{reader: bufio.NewReader(strings.NewReader(body))}
	if e, err := s.Next(); e != nil || err == nil || errors.Is(err, io.EOF) {
		t.Errorf("oversize line: %+v (%v)", e, err)
	}
}
