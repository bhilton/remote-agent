package acceptance

import (
	"crypto/tls"
	"crypto/x509"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/acceptance/tlsfixture"
	"github.com/bhilton/remote-agent/client"
)

type certificate = tlsfixture.Certificate

func issue(t *testing.T, issuer *certificate, name string, usage x509.ExtKeyUsage, offset time.Duration) *certificate {
	t.Helper()
	c, err := tlsfixture.Issue(issuer, name, usage, offset)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func putPEM(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

type tlsSetup struct {
	dir                                  string
	agentCA, clientCA, agent, controller *certificate
}

func provision(t *testing.T) *tlsSetup {
	t.Helper()
	s := &tlsSetup{dir: t.TempDir()}
	s.agentCA = issue(t, nil, "agent CA", x509.ExtKeyUsageAny, 0)
	s.clientCA = issue(t, nil, "client CA", x509.ExtKeyUsageAny, 0)
	s.issueAgent(t)
	s.controller = issue(t, s.clientCA, "controller", x509.ExtKeyUsageClientAuth, 0)
	putPEM(t, s.dir, "client-ca.crt", s.clientCA.PEM)
	return s
}

func (s *tlsSetup) issueAgent(t *testing.T) {
	t.Helper()
	s.agent = issue(t, s.agentCA, "agent", x509.ExtKeyUsageServerAuth, 0)
	putPEM(t, s.dir, "agent.crt", s.agent.PEM)
	putPEM(t, s.dir, "agent.key", s.agent.KeyPEM)
}

func (s *tlsSetup) settings() []setupOption {
	return []setupOption{inConfigDir(s.dir), tlsPaths("")}
}

func tlsPaths(dir string) setupOption {
	return withSetting("tls", map[string]string{
		"certificate": filepath.Join(dir, "agent.crt"),
		"private_key": filepath.Join(dir, "agent.key"),
		"client_ca":   filepath.Join(dir, "client-ca.crt"),
	})
}

func (s *tlsSetup) config(t *testing.T) *tls.Config {
	t.Helper()
	cfg, err := client.TLSConfig(putPEM(t, s.dir, "client.crt", s.controller.PEM),
		putPEM(t, s.dir, "client.key", s.controller.KeyPEM), putPEM(t, s.dir, "agent-ca.crt", s.agentCA.PEM))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}
