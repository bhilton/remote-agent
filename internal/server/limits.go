package server

import (
	"log/slog"
	"net/http"
	"time"
)

// readHeaderTimeout bounds how long a connection may take to send its
// request headers. It is not a setting (ADR 0042).
const readHeaderTimeout = 10 * time.Second

// NewServer returns the HTTP server for handler. A connection with no
// request in progress is closed after idleTimeout, which must be greater
// than zero; the configuration makes sure it is. Messages of the server
// itself go to log as warnings.
//
// The server has no ReadTimeout and no WriteTimeout, on purpose. They limit
// a whole request and a whole response, and a transfer of any size, a wait
// for a process and a follow are all long on purpose. The agent does not
// end a transfer that stands still either: a client sets its own limit for
// that (ADR 0042).
//
// The caller sets BaseContext.
func NewServer(handler http.Handler, log *slog.Logger, idleTimeout time.Duration) *http.Server {
	// Both modes use the same protocol for long requests (ADR 0037).
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	return &http.Server{
		Protocols:         protocols,
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       idleTimeout,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
}
