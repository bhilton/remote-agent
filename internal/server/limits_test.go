package server

import (
	"log/slog"
	"net/http"
	"testing"
	"time"
)

// The server has no limit on a whole request or a whole response. Either
// would end every large transfer on a slow link, every wait for a process
// and every follow (ADR 0042). What it does have is the idle limit it was
// given and the fixed limit for the request headers.
func TestServerHasNoLimitOnAWholeRequestOrResponse(t *testing.T) {
	const idleTimeout = 7 * time.Second
	srv := NewServer(http.NotFoundHandler(), slog.New(slog.DiscardHandler), idleTimeout)
	if srv.ReadTimeout != 0 || srv.WriteTimeout != 0 {
		t.Errorf("ReadTimeout = %s and WriteTimeout = %s, want neither", srv.ReadTimeout, srv.WriteTimeout)
	}
	if srv.IdleTimeout != idleTimeout || srv.ReadHeaderTimeout != readHeaderTimeout {
		t.Errorf("IdleTimeout = %s and ReadHeaderTimeout = %s, want %s and %s",
			srv.IdleTimeout, srv.ReadHeaderTimeout, idleTimeout, readHeaderTimeout)
	}
	if srv.ErrorLog == nil {
		t.Error("the server's own messages go nowhere")
	}
}
