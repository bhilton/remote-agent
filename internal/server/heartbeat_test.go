package server

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

// BenchmarkQuietOutputPoll measures the copy at EOF on each quiet poll.
func BenchmarkQuietOutputPoll(b *testing.B) {
	file, err := os.CreateTemp(b.TempDir(), "output")
	if err != nil {
		b.Fatal(err)
	}
	defer file.Close()
	frames := &outputFrames{w: io.Discard}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := io.Copy(frames, file); err != nil {
			b.Fatal(err)
		}
	}
}

func TestInvalidHeartbeat(t *testing.T) {
	api := newTestAPI(t)
	p := api.start(`{"argv":["prog"]}`)
	out := "/v1/processes/" + p.ID + "/stdout?"
	logs := target("/v1/follow", t.TempDir())
	for _, path := range []string{out + "heartbeat_seconds=1", out + "follow=false&heartbeat_seconds=1", logs + "&once=true&heartbeat_seconds=1"} {
		requireError(t, path, api.do(http.MethodGet, path, ""), 400, codeInvalidRequest)
	}
	for _, prefix := range []string{out + "follow=true&", logs + "&"} {
		for _, value := range []string{"", "-1", "0", "301", "1.5", "1&heartbeat_seconds=1"} {
			path := prefix + "heartbeat_seconds=" + value
			requireError(t, path, api.do(http.MethodGet, path, ""), 400, codeInvalidRequest)
		}
	}
	if r := api.do(http.MethodGet, out+"follow=true&heartbeat_seconds=300", ""); r.Code != 200 || r.Header().Get("Content-Type") != "application/vnd.remote-agent.output" {
		t.Fatalf("upper bound: %d %s", r.Code, r.Body)
	}
}

func TestOutputQuietInterval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var w bytes.Buffer
		f := outputFrames{w: &w, interval: time.Second, last: time.Now(), flush: func() {}}
		time.Sleep(750 * time.Millisecond)
		if _, err := f.Write([]byte("x")); err != nil {
			t.Fatal(err)
		}
		w.Reset()
		for i := 1; i <= 4; i++ {
			time.Sleep(500 * time.Millisecond)
			if err := f.idle(); err != nil {
				t.Fatal(err)
			}
			want := ""
			if i%2 == 0 {
				want = `{"event":"heartbeat"}` + "\n"
			}
			if w.String() != want {
				t.Fatalf("poll %d: %q, want %q", i, w.String(), want)
			}
			w.Reset()
		}
	})
}

// Use the poller's clock so the default can be checked without sleeping
// for 15 real seconds. A missing path stays quiet throughout the request.
func TestFileHeartbeatInterval(t *testing.T) {
	api := newTestAPI(t)
	path := target("/v1/follow", filepath.Join(t.TempDir(), "missing"))
	for _, tc := range []struct {
		query    string
		interval time.Duration
	}{
		{"", 15 * time.Second}, {"&once=false&heartbeat_seconds=300", 300 * time.Second},
	} {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), tc.interval+followInterval)
			defer cancel()
			r := httptest.NewRequestWithContext(ctx, http.MethodGet, path+tc.query, nil)
			w := httptest.NewRecorder()
			defer func() {
				if got := recover(); got != http.ErrAbortHandler || ctx.Err() != context.DeadlineExceeded {
					t.Fatalf("expected cancellation, got %v, %v", got, ctx.Err())
				}
				if w.Code != 200 || bytes.Count(w.Body.Bytes(), []byte(`"event":"cursor"`)) != 1 {
					t.Fatalf("after %s: %d %s", tc.interval, w.Code, w.Body)
				}
			}()
			api.handler.ServeHTTP(w, r)
		})
	}
}
