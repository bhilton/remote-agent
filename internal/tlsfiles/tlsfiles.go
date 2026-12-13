// Package tlsfiles loads PEM credentials for both ends of mutual TLS.
package tlsfiles

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
)

// KeyPair loads a certificate chain and its matching unencrypted private key.
func KeyPair(certificate, privateKey string) (tls.Certificate, error) {
	chain, err := os.ReadFile(certificate)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("tls.certificate: %w", err)
	}
	certs, err := certificates(chain)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("tls.certificate: %w", err)
	}
	key, err := os.ReadFile(privateKey)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("tls.private_key: %w", err)
	}
	block, rest := decodeBlock(bytes.TrimSpace(key))
	if block == nil || len(rest) != 0 {
		return tls.Certificate{}, errors.New("tls.private_key: expected one PEM private key")
	}
	pair, err := tls.X509KeyPair(bytes.TrimSpace(chain), bytes.TrimSpace(key))
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("tls.certificate and tls.private_key: %w", err)
	}
	// X509KeyPair checks the key against the leaf but can silently skip
	// indented intermediates. Send the complete chain we validated above.
	pair.Certificate = make([][]byte, len(certs))
	for i, cert := range certs {
		pair.Certificate[i] = cert.Raw
	}
	return pair, nil
}

// CAs returns a new trust pool containing only the CAs in path. Accepting
// a valid subset would hide an incomplete replacement (ADR 0019).
func CAs(path string) (*x509.CertPool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	certs, err := certificates(data)
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	for _, cert := range certs {
		if !cert.IsCA {
			return nil, errors.New("expected a CA certificate")
		}
		roots.AddCert(cert)
	}
	return roots, nil
}

func certificates(data []byte) ([]*x509.Certificate, error) {
	var certs []*x509.Certificate
	data = bytes.TrimSpace(data)
	for {
		block, rest := decodeBlock(data)
		if block == nil || block.Type != "CERTIFICATE" {
			return nil, errors.New("expected a PEM certificate")
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, err
		}
		certs = append(certs, cert)
		if len(rest) == 0 {
			return certs, nil
		}
		data = rest
	}
}

func decodeBlock(data []byte) (*pem.Block, []byte) {
	// pem.Decode skips junk and even malformed blocks before a good one.
	// Require it to consume exactly one block starting at the first byte.
	block, rest := pem.Decode(data)
	begin := []byte("-----BEGIN ")
	if block == nil || len(block.Headers) != 0 || !bytes.HasPrefix(data, begin) || bytes.Count(data[:len(data)-len(rest)], begin) != 1 {
		return nil, nil
	}
	return block, bytes.TrimSpace(rest)
}
