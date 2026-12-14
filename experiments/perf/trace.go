package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http/httptrace"
	"time"

	"github.com/bhilton/remote-agent/acceptance/tlsfixture"
)

type tlsDetails struct {
	Profile, Version, CipherSuite string
}

// Each request runs alone on a dedicated HTTP/1.1 transport. Count events
// because a retry can hide a failed connection behind a successful one.
type requestTrace struct {
	connections, starts, completions int
	reused                           bool
	start                            time.Time
	handshake                        time.Duration
	state                            tls.ConnectionState
	err                              error
}

func (r *requestTrace) context(ctx context.Context) context.Context {
	return httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn:           func(c httptrace.GotConnInfo) { r.connections++; r.reused = c.Reused },
		TLSHandshakeStart: func() { r.starts++; r.start = time.Now() },
		TLSHandshakeDone: func(state tls.ConnectionState, err error) {
			r.handshake = time.Since(r.start)
			r.completions++
			r.state, r.err = state, err
		},
	})
}

func (r *requestTrace) checkReuse() error {
	if r.connections != 1 || !r.reused || r.starts != 0 || r.completions != 0 {
		return fmt.Errorf("expected one reused connection, got %d connections, reused=%t, %d handshake starts, %d completions", r.connections, r.reused, r.starts, r.completions)
	}
	return nil
}

func (r *requestTrace) checkFresh() error {
	if r.connections != 1 || r.reused || r.starts != 1 || r.completions != 1 {
		return fmt.Errorf("expected one fresh TLS connection, got %d connections, reused=%t, %d handshake starts, %d completions", r.connections, r.reused, r.starts, r.completions)
	}
	if r.err != nil {
		return r.err
	}
	if !r.state.HandshakeComplete || r.state.DidResume || r.state.Version == 0 || r.state.CipherSuite == 0 || r.handshake <= 0 {
		return errors.New("invalid or resumed handshake")
	}
	return nil
}

func (r *requestTrace) details() tlsDetails {
	return tlsDetails{tlsfixture.Profile, tls.VersionName(r.state.Version), tls.CipherSuiteName(r.state.CipherSuite)}
}
