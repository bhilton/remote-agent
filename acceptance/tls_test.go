package acceptance

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

func truncatedBundle(ca *certificate) []byte {
	return append(bytes.Clone(ca.PEM), "-----BEGIN CERTIFICATE-----\n"...)
}

func TestTLSStartup(t *testing.T) {
	covers(t, "SEC-1", "SEC-4", "SEC-8", "OPS-7")
	t.Parallel()
	s := provision(t)
	config, state := writeConfig(t, s.settings()...)
	for _, bad := range [][]byte{s.controller.PEM, truncatedBundle(s.clientCA)} {
		putPEM(t, s.dir, "client-ca.crt", bad)
		code, stderr := runToExit(t, "serve", "--config", config)
		assertRefused(t, code, stderr, "tls.client_ca", state)
	}
	putPEM(t, s.dir, "client-ca.crt", s.clientCA.PEM)
	putPEM(t, s.dir, "agent.key", s.controller.KeyPEM)
	code, stderr := runToExit(t, "serve", "--config", config)
	assertRefused(t, code, stderr, "tls.", state)
}

func TestTLSDeveloperMode(t *testing.T) {
	covers(t, "SEC-2", "ADR 0019")
	t.Parallel()
	a := startAgent(t, withSetting("tls", map[string]string{"certificate": "missing"}))
	log := strings.ToLower(a.Stderr())
	if strings.Contains(log, "unknown setting") || !strings.Contains(log, "tls") || !strings.Contains(log, "ignor") {
		t.Fatalf("missing warning about ignored TLS settings: %s", a.Stderr())
	}
}

func TestTLSClientBundle(t *testing.T) {
	covers(t, "SEC-5", "ADR 0008")
	t.Parallel()
	s := provision(t)
	s.config(t)
	cert := filepath.Join(s.dir, "client.crt")
	key := filepath.Join(s.dir, "client.key")
	for _, bad := range [][]byte{s.agent.PEM, truncatedBundle(s.agentCA)} {
		ca := putPEM(t, s.dir, "agent-ca.crt", bad)
		_, err := client.TLSConfig(cert, key, ca)
		if err == nil || !strings.Contains(err.Error(), "agent CA") {
			t.Errorf("TLSConfig error = %v, want an agent CA error", err)
		}
	}
}

// Always use a fresh transport. An idle authenticated connection would
// bypass the handshake whose result the case is checking.
func freshConnection(t *testing.T, a *Agent, cfg *tls.Config, allowed bool) (*tls.ConnectionState, string) {
	t.Helper()
	hc := &http.Client{Transport: newCheckedTransport(t, cfg.Clone(), 10*time.Second)}
	defer hc.CloseIdleConnections()
	return checkConnection(t, hc, a.BaseURL, allowed)
}

func checkConnection(t *testing.T, hc *http.Client, url string, allowed bool) (*tls.ConnectionState, string) {
	t.Helper()
	resp, err := hc.Get(url + "/v1/agent")
	if err != nil {
		if allowed || !tlsRejection(err) {
			t.Fatal(err)
		}
		return nil, ""
	}
	defer resp.Body.Close()
	if !allowed {
		t.Fatalf("handshake should have failed, received %s", resp.Status)
	}
	var info client.AgentInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || resp.TLS == nil || resp.Proto != "HTTP/1.1" {
		t.Fatalf("unexpected response %s %s", resp.Proto, resp.Status)
	}
	return resp.TLS, info.InstanceID
}

// A stalled handshake says nothing about whether credentials were refused.
func tlsRejection(err error) bool { return err != nil && !interrupted(err) }

func TestTLSAuthentication(t *testing.T) {
	covers(t, "SEC-1", "SEC-5", "SEC-7", "SEC-9", "ADR 0037", "ADR 0041")
	t.Parallel()
	s := provision(t)
	cfg := s.config(t)
	a := startWithCredentials(t, cfg, s.settings()...)
	info, err := a.Client.Agent(t.Context())
	if err != nil || info.DeveloperMode {
		t.Fatalf("agent info = %v, error = %v", info, err)
	}
	status, code := sendRawWith(t, a, "GET", "/v1/agent", "", func(r *http.Request) { r.Header.Set("Origin", "https://other.example") })
	if status != 403 || code != "origin_not_allowed" {
		t.Fatalf("Origin got %d %q", status, code)
	}
	both := cfg.Clone()
	both.NextProtos = []string{"h2", "http/1.1"}
	both.ClientSessionCache = tls.NewLRUClientSessionCache(2)
	for range 2 {
		state, _ := freshConnection(t, a, both, true)
		if state.NegotiatedProtocol != "http/1.1" || state.DidResume {
			t.Fatalf("protocol %q, resumed %v", state.NegotiatedProtocol, state.DidResume)
		}
	}
	missing := cfg.Clone()
	missing.Certificates = nil
	freshConnection(t, a, missing, false)
	// Force presentation even when the issuer isn't in the server's CA list.
	for _, c := range []*certificate{
		issue(t, s.agentCA, "wrong issuer", x509.ExtKeyUsageClientAuth, 0),
		issue(t, s.clientCA, "expired", x509.ExtKeyUsageClientAuth, -2*time.Hour),
		issue(t, s.clientCA, "wrong usage", x509.ExtKeyUsageServerAuth, 0),
	} {
		bad := cfg.Clone()
		pair := &tls.Certificate{Certificate: [][]byte{c.Cert.Raw}, PrivateKey: c.Key}
		bad.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return pair, nil }
		freshConnection(t, a, bad, false)
	}
	s.agentCA = s.clientCA
	freshConnection(t, a, s.config(t), false)
	freshConnection(t, a, cfg, true)
}

func TestTLSReplacement(t *testing.T) {
	covers(t, "SEC-5", "SEC-6", "SEC-7", "OPS-8", "ADR 0041", "ADR 0053")
	t.Parallel()
	s := provision(t)
	old := s.config(t)
	a := startWithCredentials(t, old, s.settings()...)
	_, instance := freshConnection(t, a, old, true)
	newCA := issue(t, nil, "next CA", x509.ExtKeyUsageAny, 0)
	s.controller = issue(t, newCA, "next client", x509.ExtKeyUsageClientAuth, 0)
	next := s.config(t)
	freshConnection(t, a, next, false)
	putPEM(t, s.dir, "client-ca.crt", bytes.Join([][]byte{s.clientCA.PEM, newCA.PEM}, nil))
	freshConnection(t, a, old, true)
	freshConnection(t, a, next, true)
	putPEM(t, s.dir, "client-ca.crt", newCA.PEM)
	freshConnection(t, a, old, false)
	checkConnection(t, a.HTTP, a.BaseURL, true)
	putPEM(t, s.dir, "client-ca.crt", truncatedBundle(newCA))
	freshConnection(t, a, next, false)
	putPEM(t, s.dir, "client-ca.crt", newCA.PEM)
	if _, got := freshConnection(t, a, next, true); got != instance {
		t.Fatalf("client CA replacement changed instance ID from %q to %q", instance, got)
	}
	for _, offset := range []time.Duration{-2 * time.Hour, 0} {
		replacement := issue(t, s.agentCA, "replacement", x509.ExtKeyUsageServerAuth, offset)
		putPEM(t, s.dir, "agent.crt", replacement.PEM)
		freshConnection(t, a, next, false)
		putPEM(t, s.dir, "agent.key", replacement.KeyPEM)
		state, got := freshConnection(t, a, next, offset == 0)
		if state != nil && got != instance {
			t.Fatalf("server credential replacement changed instance ID from %q to %q", instance, got)
		}
		if state != nil && !state.PeerCertificates[0].Equal(replacement.Cert) {
			t.Fatal("new connection received stale certificate")
		}
	}
}
