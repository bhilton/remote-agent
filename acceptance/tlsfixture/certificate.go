// Package tlsfixture issues temporary ECDSA P-256 certificates for tests and measurements.
package tlsfixture

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"time"
)

// Certificate holds a throwaway identity. No host name or IP address matches
// the listener, so successful requests also exercise ADR 0008.
type Certificate struct {
	Cert        *x509.Certificate
	Key         *ecdsa.PrivateKey
	PEM, KeyPEM []byte
}

// Profile identifies the key algorithm and curve used for all fixture certificates.
const Profile = "ECDSA P-256"

// Issue creates a root for ExtKeyUsageAny or a leaf for the supplied usage.
func Issue(issuer *Certificate, name string, usage x509.ExtKeyUsage, offset time.Duration) (*Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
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
		issuer = &Certificate{Cert: template, Key: key}
	}
	der, err := x509.CreateCertificate(rand.Reader, template, issuer.Cert, &key.PublicKey, issuer.Key)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	return &Certificate{
		Cert: cert, Key: key,
		PEM:    pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		KeyPEM: pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}),
	}, nil
}
