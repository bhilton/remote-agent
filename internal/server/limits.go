package server

import (
	"log/slog"
	"net/http"
	"time"
)

// readHeaderTimeout bounds how long a connection may take to send its
// request headers. It is not a setting (ADR 0035).
const readHeaderTimeout = 10 * time.Second

// Limits bound what a client can hold on to (ADR 0035). All must be
// greater than zero; the configuration makes sure they are.
type Limits struct {
	// IdleTimeout is how long a connection with no request in progress
	// stays open.
	IdleTimeout time.Duration
	// StallTimeout is how long a read of a request body, or a write of a
	// response, may wait for the client before the request is ended.
	StallTimeout time.Duration
	// MaxOpen is how many connections are open at a time. It is a limit on
	// the listener, not on the server: NewServer does not use it, and the
	// caller serves on LimitConnections with it.
	MaxOpen int
}

// NewServer returns the HTTP server for handler, with the agent's limits on
// connections. Messages of the server itself go to log as warnings.
//
// The server has no ReadTimeout and no WriteTimeout, on purpose. They limit
// a whole request and a whole response, and a transfer of any size, a wait
// for a process and a follow are all long on purpose. A transfer that
// stands still is ended by the stall guard instead, which limits each read
// and each write on its own.
//
// The stall guard is the outermost handler, so that it also covers the
// responses that the other guards write. The caller sets BaseContext.
func NewServer(handler http.Handler, log *slog.Logger, limits Limits) *http.Server {
	return &http.Server{
		Handler:           guardStalls(handler, limits.StallTimeout, log),
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       limits.IdleTimeout,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
}
