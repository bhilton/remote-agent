package agent

import (
	"crypto/tls"
	"fmt"

	"github.com/bhilton/remote-agent/internal/config"
	"github.com/bhilton/remote-agent/internal/tlsfiles"
)

// loadTLS checks loadability at startup and again for each new connection.
// No previous identity or trust pool survives a failed reload (ADR 0041).
func loadTLS(paths *config.TLS) (*tls.Config, error) {
	pair, err := tlsfiles.KeyPair(paths.Certificate, paths.PrivateKey)
	if err != nil {
		return nil, err
	}
	roots, err := tlsfiles.CAs(paths.ClientCA)
	if err != nil {
		return nil, fmt.Errorf("tls.client_ca: %w", err)
	}
	return &tls.Config{
		Certificates:           []tls.Certificate{pair},
		ClientAuth:             tls.RequireAndVerifyClientCert,
		ClientCAs:              roots,
		SessionTicketsDisabled: true,
		NextProtos:             []string{"http/1.1"},
	}, nil
}
