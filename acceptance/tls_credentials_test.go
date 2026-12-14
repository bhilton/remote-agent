package acceptance

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

// certificate holds a throwaway identity. No host name or IP address matches
// the listener, so successful requests also exercise ADR 0008.
type certificate struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  []byte
}

func issue(t *testing.T, issuer *certificate, name string, usage x509.ExtKeyUsage, offset time.Duration) *certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(offset)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: name},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, BasicConstraintsValid: true,
		IsCA: usage == x509.ExtKeyUsageAny,
	}
	if template.IsCA {
		template.KeyUsage |= x509.KeyUsageCertSign
	} else {
		template.ExtKeyUsage = []x509.ExtKeyUsage{usage}
	}
	if issuer == nil {
		issuer = &certificate{cert: template, key: key}
	}
	der, err := x509.CreateCertificate(rand.Reader, template, issuer.cert, &key.PublicKey, issuer.key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return &certificate{cert, key, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
}

func putPEM(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func (c *certificate) writeKey(t *testing.T, dir, name string) string {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(c.key)
	if err != nil {
		t.Fatal(err)
	}
	return putPEM(t, dir, name, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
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
	s.agent = issue(t, s.agentCA, "agent", x509.ExtKeyUsageServerAuth, 0)
	s.controller = issue(t, s.clientCA, "controller", x509.ExtKeyUsageClientAuth, 0)
	putPEM(t, s.dir, "agent.crt", s.agent.pem)
	s.agent.writeKey(t, s.dir, "agent.key")
	putPEM(t, s.dir, "client-ca.crt", s.clientCA.pem)
	return s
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
	cfg, err := client.TLSConfig(putPEM(t, s.dir, "client.crt", s.controller.pem),
		s.controller.writeKey(t, s.dir, "client.key"), putPEM(t, s.dir, "agent-ca.crt", s.agentCA.pem))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}
