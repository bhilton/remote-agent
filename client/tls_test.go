package client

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
	"strings"
	"testing"
	"time"
)

type identity struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func issue(t *testing.T, parent *identity, name string, usage x509.ExtKeyUsage) *identity {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		BasicConstraintsValid: true, IsCA: usage == x509.ExtKeyUsageAny,
		ExtKeyUsage: []x509.ExtKeyUsage{usage},
	}
	if parent == nil {
		parent = &identity{template, key}
	}
	der, err := x509.CreateCertificate(rand.Reader, template, parent.cert, &key.PublicKey, parent.key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return &identity{cert, key}
}

func (id *identity) pem() string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: id.cert.Raw}))
}

func TestTLSConfig(t *testing.T) {
	root := issue(t, nil, "root", x509.ExtKeyUsageAny)
	intermediate := issue(t, root, "intermediate", x509.ExtKeyUsageAny)
	server := issue(t, intermediate, "agent", x509.ExtKeyUsageServerAuth)
	client := issue(t, intermediate, "controller", x509.ExtKeyUsageClientAuth)
	key, err := x509.MarshalPKCS8PrivateKey(client.key)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(name, content string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	// Whitespace between PEM blocks must not silently drop an intermediate.
	chain := write("chain", client.pem()+"  "+intermediate.pem())
	private := write("key", string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key})))
	roots := write("roots", " \n"+root.pem()+"\n\t")
	cfg, err := TLSConfig(chain, private, roots)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Certificates) != 1 || len(cfg.Certificates[0].Certificate) != 2 {
		t.Fatal("client chain incomplete")
	}
	if cfg.VerifyConnection == nil {
		t.Fatal("missing server verification")
	}
	verify := func(certs ...*x509.Certificate) error {
		return cfg.VerifyConnection(tls.ConnectionState{PeerCertificates: certs})
	}
	if err := verify(server.cert, intermediate.cert); err != nil {
		t.Fatal(err)
	}
	if verify(server.cert) == nil {
		t.Error("accepted missing intermediate")
	}
	if verify(client.cert, intermediate.cert) == nil {
		t.Error("accepted client-only certificate for server")
	}

	const partial = "-----BEGIN CERTIFICATE-----\n"
	for _, bad := range []string{"", partial + root.pem(), "junk\n" + root.pem(), root.pem() + server.pem(), root.pem() + partial + "YQ==\n-----END CERTIFICATE-----\n"} {
		if _, err := TLSConfig(chain, private, write("bad", bad)); err == nil {
			t.Errorf("accepted malformed CA file of length %d", len(bad))
		}
	}
	for _, tc := range []struct{ cert, key, ca, want string }{
		{dir, private, roots, "tls.certificate"},
		{chain, dir, roots, "tls.private_key"},
		{chain, private, dir, "agent CA"},
		{write("partial", client.pem()+partial), private, roots, "tls.certificate"},
		{chain, write("corrupt", "-----BEGIN PRIVATE KEY-----\nYQ==\n-----END PRIVATE KEY-----\n"), roots, "tls.private_key"},
	} {
		if _, err := TLSConfig(tc.cert, tc.key, tc.ca); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("got %v, want error for %s", err, tc.want)
		}
	}
}
