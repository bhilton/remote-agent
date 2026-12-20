package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"time"

	"github.com/bhilton/remote-agent/acceptance/tlsfixture"
	"github.com/bhilton/remote-agent/client"
	"github.com/bhilton/remote-agent/internal/tlsfiles"
)

func agentFiles(dir string) map[string]string {
	return map[string]string{
		"certificate": filepath.Join(dir, "agent.crt"),
		"private_key": filepath.Join(dir, "agent.key"),
		"client_ca":   filepath.Join(dir, "client-ca.crt"),
	}
}

func provisionTLS(dir string) (*tls.Config, error) {
	for _, peer := range []struct {
		name  string
		usage x509.ExtKeyUsage
	}{
		{"agent", x509.ExtKeyUsageServerAuth}, {"client", x509.ExtKeyUsageClientAuth},
	} {
		root, err := tlsfixture.Issue(nil, peer.name+" CA", x509.ExtKeyUsageAny, 0)
		if err != nil {
			return nil, err
		}
		leaf, err := tlsfixture.Issue(root, peer.name, peer.usage, 0)
		if err != nil {
			return nil, err
		}
		for suffix, data := range map[string][]byte{"-ca.crt": root.PEM, ".crt": leaf.PEM, ".key": leaf.KeyPEM} {
			if err := os.WriteFile(filepath.Join(dir, peer.name+suffix), data, 0600); err != nil {
				return nil, err
			}
		}
	}
	return client.TLSConfig(filepath.Join(dir, "client.crt"), filepath.Join(dir, "client.key"), filepath.Join(dir, "agent-ca.crt"))
}

func checkAgent(got *client.AgentInfo, dev bool, ready *client.AgentInfo) error {
	if got.StartedAt.IsZero() || got.OS != runtime.GOOS || got.Arch != runtime.GOARCH || got.DeveloperMode != dev {
		return errors.New("unexpected agent start, platform or developer mode")
	}
	// Each response decodes a known elevation into a fresh pointer.
	if ready != nil && !reflect.DeepEqual(got, ready) {
		return errors.New("agent changed after readiness")
	}
	return nil
}

func (a agent) freshClient() (*client.Client, error) {
	transport := &http.Transport{TLSClientConfig: a.tlsConfig, DisableKeepAlives: true}
	return client.New(a.url, client.WithHTTPClient(&http.Client{Transport: transport}))
}

func (e *experiment) measureTLS(ctx context.Context, a agent) error {
	if err := e.measureTransfers(ctx, a); err != nil {
		return err
	}
	c, err := a.freshClient()
	if err != nil {
		return err
	}
	var before counters
	for i := -warmups; i < observations; i++ {
		if i == 0 {
			before, err = readCounters(a.pid)
			if err != nil {
				return err
			}
		}
		handshake, request, err := freshRequest(ctx, c, a.ready, e.TLS)
		if err != nil {
			return fmt.Errorf("fresh request %d: %w", i, err)
		}
		if i >= 0 {
			e.Samples["tls_handshake_ms"] = append(e.Samples["tls_handshake_ms"], ms(handshake))
			e.Samples["tls_fresh_request_ms"] = append(e.Samples["tls_fresh_request_ms"], ms(request))
		}
	}
	if err := e.recordCPU(a.pid, "tls_fresh_request", before, 0); err != nil {
		return err
	}
	return e.measureCredentials(a.root)
}

func freshRequest(ctx context.Context, c *client.Client, ready *client.AgentInfo, want tlsDetails) (time.Duration, time.Duration, error) {
	var trace requestTrace
	ctx = trace.context(ctx)
	start := tlsNow()
	got, err := c.Agent(ctx)
	elapsed := start.elapsed()
	if err != nil {
		return 0, 0, err
	}
	if err := checkAgent(got, false, ready); err != nil {
		return 0, 0, err
	}
	if err := trace.checkFresh(); err != nil {
		return 0, 0, err
	}
	if trace.details() != want || trace.handshake > elapsed {
		return 0, 0, errors.New("changed TLS negotiation or impossible handshake time")
	}
	return trace.handshake, elapsed, nil
}

func (e *experiment) measureCredentials(dir string) error {
	paths := agentFiles(dir)
	cert, key, ca := paths["certificate"], paths["private_key"], paths["client_ca"]
	for i := -warmups; i < observations; i++ {
		start := tlsNow()
		if _, err := tlsfiles.KeyPair(cert, key); err != nil {
			return err
		}
		_, err := tlsfiles.CAs(ca)
		elapsed := start.elapsed()
		if err != nil {
			return err
		}
		if elapsed <= 0 {
			return errors.New("nonpositive credential load time")
		}
		if i >= 0 {
			e.Samples["tls_credentials_ms"] = append(e.Samples["tls_credentials_ms"], ms(elapsed))
		}
	}
	return nil
}
