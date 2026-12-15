package acceptance

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"
)

func TestAllowances(t *testing.T) {
	covers(t, "QA-1", "ADR 0022")
	var a allowance
	for _, s := range []string{"", "nonsense", "0", "-1s", "24h1ns"} {
		if a.set(s) == nil {
			t.Errorf("accepted %q", s)
		}
	}
	if a.or(time.Minute) != time.Minute || a.or(10*time.Second) != 10*time.Second {
		t.Fatal("lost phase defaults")
	}
	if a.set("60s") != nil || a.or(10*time.Second) != time.Minute {
		t.Fatal("explicit default did not replace shorter phase")
	}
	if a.set("24h") != nil || a.or(time.Minute) != 24*time.Hour {
		t.Fatal("24h must be allowed")
	}
}

func TestCaseReserve(t *testing.T) {
	covers(t, "QA-1", "ADR 0022")
	now := time.Now()
	for duration, reserve := range map[time.Duration]time.Duration{time.Minute: 6 * time.Second, time.Hour: 10 * time.Second} {
		end := now.Add(duration)
		if end.Sub(caseDeadline(now, end)) != reserve {
			t.Errorf("wrong reserve for %s", duration)
		}
	}
	if caseContext(t) != caseContext(t) {
		t.Fatal("restart replaced case budget")
	}
	t.Cleanup(func() {
		ctx, cancel := cleanupContext(t)
		defer cancel()
		if t.Context().Err() == nil || ctx.Err() != nil {
			t.Error("cleanup lost its reserve")
		}
	})
}

func TestObservationRetries(t *testing.T) {
	covers(t, "QA-1", "ADR 0022")
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		parent, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		w := observe(parent, start, allowance(time.Minute), 40*time.Millisecond)
		defer w.cancel()
		for _, ms := range []int{0, 20, 20, 40, 80, 160, 320, 640, 1000} {
			before := time.Now()
			if !w.next() || time.Since(before) != time.Duration(ms)*time.Millisecond {
				t.Fatalf("expected %dms pause, got %s", ms, time.Since(before))
			}
		}
		if w.next() || w.attempts != 9 || time.Since(start) != 3*time.Second || !strings.Contains(w.String(), "parent") {
			t.Fatalf("retry exceeded parent: %s", w)
		}
		w = observe(parent, time.Now(), 0, time.Minute)
		defer w.cancel()
		if w.next() {
			t.Error("attempted after expiry")
		}
	})
}

func TestAgentStderrTail(t *testing.T) {
	covers(t, "QA-1", "ADR 0022")
	b := &lockedBuffer{limit: 16 << 10}
	full := strings.Repeat("a", 16<<10)
	io.WriteString(b, full)
	if b.String() != full {
		t.Fatal("truncated at limit")
	}
	for _, s := range []string{"b", "prefix" + full[1:] + "b"} {
		if n, err := io.WriteString(b, s); err != nil || n != len(s) || b.String() != "[stderr truncated]\n"+full[1:]+"b" {
			t.Fatal("lost tail or truncation marker")
		}
	}
}

func TestInfrastructureIsNotRejection(t *testing.T) {
	covers(t, "QA-1", "ADR 0022")
	for _, err := range []error{context.Canceled, context.DeadlineExceeded, os.ErrDeadlineExceeded} {
		if tlsRejection(fmt.Errorf("handshake: %w", err)) {
			t.Errorf("accepted %v as TLS rejection", err)
		}
	}
	if !tlsRejection(errors.New("unknown certificate")) {
		t.Error("rejection treated as timeout")
	}
	w := observe(caseContext(t), time.Now(), 0, helperAnswerWait)
	defer w.cancel()
	reader := io.MultiReader(strings.NewReader("identity"), iotest.ErrReader(os.ErrDeadlineExceeded))
	ok, err := identityReply(w, reader, "identity")
	if ok || err == nil || !strings.Contains(err.Error(), "identity") {
		t.Fatalf("exact prefix with no EOF: %v, %v", ok, err)
	}
}

type streamTransport func(*http.Request) (*http.Response, error)

func (f streamTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestStreamBudget(t *testing.T) {
	covers(t, "QA-1", "ADR 0022")
	api, err := loadAPIDocument()
	if err != nil {
		t.Fatal(err)
	}
	for _, cause := range []string{"case", "request", "close"} {
		t.Run(cause, func(t *testing.T) {
			base, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			req, err := http.NewRequestWithContext(ctx, "GET", "http://example.invalid/v1/files/content?path=x", nil)
			if err != nil {
				t.Fatal(err)
			}
			var seen context.Context
			tr := &checkedTransport{base: base, report: t, api: api, fallback: time.Minute, next: streamTransport(func(r *http.Request) (*http.Response, error) {
				seen = r.Context()
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {byteStream}}, Body: io.NopCloser(strings.NewReader("x"))}, nil
			})}
			resp, err := tr.RoundTrip(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			end, ok := seen.Deadline()
			parent, _ := base.Deadline()
			if !ok || end.After(parent) || seen.Err() != nil {
				t.Fatalf("stream context: %v", seen)
			}
			switch cause {
			case "case":
				cancel()
			case "request":
				stop()
			case "close":
				resp.Body.Close()
			}
			select {
			case <-seen.Done():
				if !errors.Is(seen.Err(), context.Canceled) {
					t.Fatal(seen.Err())
				}
			case <-time.After(2 * time.Second):
				t.Fatal("stream still active")
			}
		})
	}
}

func TestHelperWaits(t *testing.T) {
	covers(t, "QA-1", "ADR 0022")
	t.Parallel()
	for _, step := range []string{"await:", "spawn:await:"} {
		path := filepath.Join(t.TempDir(), "closed")
		args := helperSteps(helperBinary, allowance(30*time.Millisecond), step+path)
		w := observeOnce(caseContext(t), *helperLimit, time.Minute)
		cmd := exec.CommandContext(w.ctx, args[0], args[1:]...)
		err := cmd.Run()
		expired := w.expired()
		w.cancel()
		if expired || cmd.ProcessState == nil {
			t.Fatalf("running %s (%s): %v", step, w, err)
		}
		// A spawned helper can outlive its parent. Observe its marker within
		// the same budget without keeping the parent's stderr pipe open.
		awaitFileSince(t, path+".timeout", w.start)
		if err := gateTimeout(path); err == nil || !strings.Contains(err.Error(), "allowance 30ms") || !strings.Contains(err.Error(), path) {
			t.Fatalf("%s: missing gate expiry evidence: %v", step, err)
		}
	}
	// A late helper can start after cleanup has already removed the gate
	// directory. Avoid racing its periodic check against a short allowance.
	dir := t.TempDir()
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	args := helperSteps(helperBinary, allowance(time.Hour), "await:"+filepath.Join(dir, "gate"))
	w := observeOnce(caseContext(t), *helperLimit, time.Minute)
	defer w.cancel()
	out, err := exec.CommandContext(w.ctx, args[0], args[1:]...).CombinedOutput()
	if w.expired() || err == nil || !strings.Contains(string(out), "directory removed") {
		t.Fatalf("waiting for helper after removal of %s (%s): %v (%s)", dir, w, err, out)
	}
}
