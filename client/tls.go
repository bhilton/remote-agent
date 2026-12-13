package client

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"

	"github.com/bhilton/remote-agent/internal/tlsfiles"
)

// TLSConfig loads a client certificate chain, its private key and the trusted
// agent CAs from PEM files. Install the result on an HTTPS transport passed
// through WithHTTPClient. Call again to load replacement files.
//
// Agents change names when reimaged. Verification checks the chain, server
// usage and validity period without matching a host name. Any agent issued
// by one of these CAs can therefore answer at the requested address.
func TLSConfig(certificate, privateKey, agentCA string) (*tls.Config, error) {
	pair, err := tlsfiles.KeyPair(certificate, privateKey)
	if err != nil {
		return nil, err
	}
	roots, err := tlsfiles.CAs(agentCA)
	if err != nil {
		return nil, fmt.Errorf("agent CA: %w", err)
	}
	return &tls.Config{
		Certificates: []tls.Certificate{pair},
		// The built-in check requires a host name. VerifyConnection performs
		// the full server chain check with DNSName deliberately empty (ADR 0008).
		InsecureSkipVerify: true,
		VerifyConnection: func(state tls.ConnectionState) error {
			intermediates := x509.NewCertPool()
			for _, cert := range state.PeerCertificates[1:] {
				intermediates.AddCert(cert)
			}
			_, err := state.PeerCertificates[0].Verify(x509.VerifyOptions{
				Roots: roots, Intermediates: intermediates,
			})
			return err
		},
	}, nil
}
