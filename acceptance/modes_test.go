package acceptance

import (
	"context"
	"crypto/tls"
	"net"
	"testing"
)

// agentMode shares credentials across starts within one case. Only the
// case decides whether those starts also share state (ADR 0022).
type agentMode struct {
	client *tls.Config
	dir    string
}

func bothModes(t *testing.T, test func(*testing.T, agentMode)) {
	t.Helper()
	t.Run("dev", func(t *testing.T) { test(t, agentMode{}) })
	t.Run("tls", func(t *testing.T) {
		s := provision(t)
		test(t, agentMode{client: s.config(t), dir: s.dir})
	})
}

func (m agentMode) developer() bool { return m.client == nil }

func (m agentMode) start(t *testing.T, opts ...setupOption) *Agent {
	t.Helper()
	if !m.developer() {
		opts = append(opts, tlsPaths(m.dir))
	}
	return startWithCredentials(t, m.client, opts...)
}

// CloseWrite must close the sending half of the protocol carrying HTTP.
// Closing TCP underneath TLS would skip the TLS close notification.
type halfCloser interface {
	net.Conn
	CloseWrite() error
}

func (m agentMode) dial(ctx context.Context, host string) (halfCloser, error) {
	if !m.developer() {
		d := &tls.Dialer{Config: m.client}
		conn, err := d.DialContext(ctx, "tcp", host)
		if err != nil {
			return nil, err
		}
		return conn.(*tls.Conn), nil
	}
	conn, err := new(net.Dialer).DialContext(ctx, "tcp", host)
	if err != nil {
		return nil, err
	}
	return conn.(*net.TCPConn), nil
}
