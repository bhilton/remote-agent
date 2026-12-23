//go:build !acceptance_bundle

package acceptance

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

const rehearsalAgent = `{"version":"0.0.0-dev","os":"linux","arch":"arm64","instance_id":"instance-a","started_at":"2026-01-01T00:00:00Z","developer_mode":false,"request_index_complete":true,"process_containment":"cgroup","process_containment_available":true,"process_cleanup_ready":true,"boot_id":"boot-a","boot_mode":"normal"}`

// TestRehearsalAssignment changes the serving identity between observation
// and submission. A trusted replacement must never receive the workload.
func TestRehearsalAssignment(t *testing.T) {
	covers(t, "QA-1", "SEC-8", "ADR 0008", "ADR 0047")
	s := provision(t)
	pair := func(c *certificate) tls.Certificate {
		p, err := tls.X509KeyPair(c.PEM, c.KeyPEM)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	first := pair(s.agent)
	other := pair(issue(t, s.agentCA, "replacement", x509.ExtKeyUsageServerAuth, 0))
	var changed atomic.Bool
	var requests atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "GET" {
			http.Error(w, "unexpected work", 500)
			return
		}
		fmt.Fprint(w, rehearsalAgent)
	}))
	roots := x509.NewCertPool()
	roots.AddCert(s.clientCA.Cert)
	srv.TLS = &tls.Config{ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: roots, GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
		if changed.Load() {
			return &other, nil
		}
		return &first, nil
	}}
	srv.StartTLS()
	defer srv.Close()
	cfg := s.config(t)
	cfg.ServerName = "fixture"
	pinAgent(cfg, s.agent.Cert)
	api, err := (rebootCase{url: srv.URL, tls: cfg}).newClient()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	agent, err := api.Agent(ctx)
	if err != nil {
		t.Fatal(err)
	}
	changed.Store(true)
	_, _, err = api.StartProcess(ctx, client.StartRequest{ExpectedInstanceID: agent.InstanceID, RequestID: "request-1", Argv: []string{"controlled-workload"}}, client.ProcessOptions{})
	if !errors.Is(err, errAgentMismatch) || requests.Load() != 1 {
		t.Fatalf("replacement received work or was accepted: %d total HTTP requests, error %v", requests.Load(), err)
	}
}
