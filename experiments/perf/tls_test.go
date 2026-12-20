package main

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net/http/httptrace"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

func TestBatchCPU(t *testing.T) {
	for _, tc := range []struct {
		delta time.Duration
		gib   float64
		want  batchCPU
	}{
		{0, 1, batchCPU{BelowResolution: true}},
		{10 * time.Millisecond, 5.0 / 1024, batchCPU{MS: 10, MSPerGiB: 2048}},
		{20 * time.Millisecond, 0, batchCPU{MS: 20, MSPerRequest: 0.2}},
	} {
		got, err := normalizeCPU(time.Second, time.Second+tc.delta, tc.gib)
		if err != nil || got != tc.want {
			t.Errorf("got %+v, %v, want %+v", got, err, tc.want)
		}
	}
	if _, err := normalizeCPU(time.Second, 0, 0); err == nil {
		t.Error("accepted decreasing CPU")
	}
}

func TestConnectionTrace(t *testing.T) {
	state := tls.ConnectionState{HandshakeComplete: true, Version: tls.VersionTLS13, CipherSuite: tls.TLS_AES_128_GCM_SHA256}
	for _, name := range []string{"fresh", "reuse", "reconnect", "retry", "retry fresh", "repeated TLS", "resumption", "failed TLS", "incomplete TLS", "missing connection"} {
		var trace requestTrace
		hooks := httptrace.ContextClientTrace(trace.context(t.Context()))
		s := state
		var err error
		switch name {
		case "resumption":
			s.DidResume = true
		case "failed TLS":
			err = errors.New("handshake failed")
		case "incomplete TLS":
			s.HandshakeComplete = false
		case "retry", "retry fresh":
			hooks.GotConn(httptrace.GotConnInfo{Reused: true})
		case "repeated TLS":
			hooks.TLSHandshakeStart()
			hooks.TLSHandshakeDone(s, nil)
		}
		reuse := name == "reuse" || name == "retry"
		if !reuse && name != "reconnect" {
			hooks.TLSHandshakeStart()
			hooks.TLSHandshakeDone(s, err)
			// The synthetic callbacks can complete within a single clock tick.
			trace.handshake = time.Millisecond
		}
		if name != "missing connection" {
			hooks.GotConn(httptrace.GotConnInfo{Reused: reuse})
		}
		if err := trace.checkReuse(); (err == nil) != (name == "reuse") {
			t.Errorf("reuse check for %s: %v", name, err)
		}
		if err := trace.checkFresh(); (err == nil) != (name == "fresh") {
			t.Errorf("fresh check for %s: %v", name, err)
		}
	}
}

func TestAgentElevation(t *testing.T) {
	ready := client.AgentInfo{StartedAt: time.Now(), OS: runtime.GOOS, Arch: runtime.GOARCH, Elevated: new(bool)}
	got := ready
	got.Elevated = new(bool)
	if err := checkAgent(&got, false, &ready); err != nil {
		t.Error(err)
	}
	*got.Elevated = true
	if checkAgent(&got, false, &ready) == nil {
		t.Error("accepted changed elevation")
	}
}

func TestAgentIdentity(t *testing.T) {
	ready := client.AgentInfo{StartedAt: time.Now(), OS: runtime.GOOS, Arch: runtime.GOARCH}
	for name, alter := range map[string]func(*client.AgentInfo){
		"missing start": func(a *client.AgentInfo) { a.StartedAt = time.Time{} },
		"OS":            func(a *client.AgentInfo) { a.OS = "other" },
		"architecture":  func(a *client.AgentInfo) { a.Arch = "other" },
		"mode":          func(a *client.AgentInfo) { a.DeveloperMode = true },
		"restart":       func(a *client.AgentInfo) { a.StartedAt = a.StartedAt.Add(time.Second) },
	} {
		got := ready
		alter(&got)
		if name != "restart" && checkAgent(&got, false, nil) == nil {
			t.Errorf("accepted %s at readiness", name)
		}
		if checkAgent(&got, false, &ready) == nil {
			t.Errorf("accepted %s", name)
		}
	}
}

// Exercise the actual launcher and both connection policies without requiring
// process counters or large transfers on a development machine.
func TestTLSConnections(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "agent.exe")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", binary, "github.com/bhilton/remote-agent/cmd/remote-agent")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	e := experiment{agent: binary, scratch: dir, Samples: make(map[string][]float64)}
	err := e.runAgent(t.Context(), true, func(ctx context.Context, a agent) error {
		source := filepath.Join(a.root, "data")
		if _, err := prepare(source, 32); err != nil {
			return err
		}
		var trace requestTrace
		if _, err := receive(trace.context(ctx), a, source, 32, io.Discard); err != nil {
			return err
		}
		if err := trace.checkReuse(); err != nil {
			return err
		}
		if _, _, err := freshRequest(ctx, a.Client, a.ready, e.TLS); err == nil {
			t.Error("accepted a pooled request as fresh")
		}
		c, err := a.freshClient()
		if err != nil {
			return err
		}
		for range 2 {
			h, r, err := freshRequest(ctx, c, a.ready, e.TLS)
			if err != nil {
				return err
			}
			if h <= 0 || r < h {
				t.Errorf("handshake %v, request %v", h, r)
			}
		}
		wrong := e.TLS
		wrong.CipherSuite = "other"
		if _, _, err := freshRequest(ctx, c, a.ready, wrong); err == nil {
			t.Error("accepted a changed cipher suite")
		}
		return e.measureCredentials(a.root)
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := len(e.Samples["tls_credentials_ms"]); n != observations {
		t.Fatalf("%d credential samples", n)
	}
	for i, sample := range e.Samples["tls_credentials_ms"] {
		if sample <= 0 {
			t.Errorf("credential sample %d: %g ms", i, sample)
		}
	}
}
