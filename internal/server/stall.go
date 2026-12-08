package server

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"sync/atomic"
	"time"
)

// This file holds the stall guard: it ends a transfer in which no byte
// moves for the stall limit (ADR 0035).
//
// It sets a deadline on the connection for each read of the request body
// and each write of the response, always "now plus the limit" for the one
// operation that is about to happen. A deadline matters only while a read
// or a write is blocked, so a request that waits for a process, or a
// follow with nothing to send, is not affected.
//
// The rules below follow from how the HTTP/1 server of net/http uses the
// same connection deadlines. The tests in stall_test.go show each one.
//
//   - Once the request body has been read to its end, and from the start
//     for a request without one, the server reads the connection in the
//     background to notice a client that goes away. A read deadline would
//     end that read and cancel the request's context. So a read deadline is
//     set only while the body is open, which is never while that read runs.
//   - When a handler answers before it has read the whole body, the server
//     reads up to 256 KiB of the rest before it sends the response headers,
//     to be able to reuse the connection. Left to the server, that read
//     happens inside a write, under the write's deadline or under none.
//     The guard does it itself instead, under a read deadline of its own,
//     before the first write (see closeBody).
//   - After a stall the expired read deadline is left in place, so that the
//     server's own read of the rest fails at once. The server then sends
//     the response and closes the connection.

// stallError is what a read of a request body returns when no byte arrived
// for the stall limit. A handler answers it with status 408.
type stallError struct {
	waited time.Duration
}

func (e *stallError) Error() string {
	return "the request body stopped arriving: no byte came for " +
		strconv.FormatFloat(e.waited.Seconds(), 'f', -1, 64) + " seconds"
}

// stalled reports whether err comes from a request body that stopped
// arriving.
func stalled(err error) bool {
	var stall *stallError
	return errors.As(err, &stall)
}

// The states of a request body, as the guard knows it.
const (
	// bodyOpen is a body of which neither the handler nor the guard has
	// reached the end.
	bodyOpen int32 = iota
	// bodyDone is a body read to its end or closed, and a request without
	// one. The server may be reading the connection in the background.
	bodyDone
	// bodyStalled is a body that stopped arriving.
	bodyStalled
)

// What stood still, for the log.
const (
	stalledNothing int32 = iota
	stalledRequestBody
	stalledResponse
)

// guardStalls returns a handler that ends a request whose body, or whose
// response, stands still for longer than stall. Each request it ends is
// written to log.
func guardStalls(next http.Handler, stall time.Duration, log *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t := &transfer{controller: http.NewResponseController(w), stall: stall}
		if r.Body == nil || r.Body == http.NoBody || r.ContentLength == 0 {
			t.body.Store(bodyDone)
		} else {
			t.requestBody = r.Body
			r = r.WithContext(r.Context())
			r.Body = &guardedBody{ReadCloser: r.Body, t: t}
		}
		// Deferred, so that it also runs for a handler that ends its
		// response with a panic after a failed write.
		defer t.finish(log, r)
		next.ServeHTTP(&guardedWriter{ResponseWriter: w, t: t}, r)
	})
}

// transfer is the state of one request that the guard keeps.
type transfer struct {
	// controller reaches the connection of the response. On a writer that
	// is not a connection, such as a recorder in a test, setting a
	// deadline fails with http.ErrNotSupported. That is ignored: there is
	// then nothing to limit.
	controller *http.ResponseController
	stall      time.Duration
	// requestBody is the body as the server made it, nil for a request
	// without one.
	requestBody io.Closer
	body        atomic.Int32
	// stalledPart is what stood still, if anything did.
	stalledPart atomic.Int32
}

func (t *transfer) deadline() time.Time {
	return time.Now().Add(t.stall)
}

// beforeRead gives a read of the body the stall limit.
func (t *transfer) beforeRead() {
	if t.body.Load() == bodyOpen {
		_ = t.controller.SetReadDeadline(t.deadline())
	}
}

// afterRead records what a read of the body found, and turns a read that
// ran into its deadline into a stallError.
//
// The read deadline is not cleared at the end of the body: the server does
// that itself when it starts its background read, inside the read that
// reaches the end.
func (t *transfer) afterRead(err error) error {
	switch {
	case err == io.EOF:
		t.body.CompareAndSwap(bodyOpen, bodyDone)
	case errors.Is(err, os.ErrDeadlineExceeded):
		t.bodyStalled()
		return &stallError{waited: t.stall}
	}
	return err
}

// bodyStalled records a body that stopped arriving. The expired deadline
// stays in place, so that the server's own read of the rest fails at once
// and the response can go out.
func (t *transfer) bodyStalled() {
	t.body.Store(bodyStalled)
	t.stalledPart.CompareAndSwap(stalledNothing, stalledRequestBody)
}

// closeBody closes a body that is still open when the response starts.
//
// An HTTP/1 handler cannot read its body once the response has started:
// the server reads what is left of it, or gives up on it, when it sends
// the response headers. Closing it here does the same, at a point where
// the guard can give that read the stall limit as a read of its own.
// Left to the server it would happen in the middle of a write, and use up
// the time of the write. And once that read has reached the end, the
// server reads the connection in the background, which a read deadline
// set for a later write would end.
func (t *transfer) closeBody() error {
	if t.body.Load() != bodyOpen {
		return nil
	}
	_ = t.controller.SetReadDeadline(t.deadline())
	err := t.requestBody.Close()
	if errors.Is(err, os.ErrDeadlineExceeded) {
		t.bodyStalled()
		return &stallError{waited: t.stall}
	}
	t.body.Store(bodyDone)
	return err
}

// beforeWrite gives a write or a flush of the response the stall limit.
func (t *transfer) beforeWrite() {
	_ = t.closeBody()
	_ = t.controller.SetWriteDeadline(t.deadline())
}

// afterWrite records a write that ran into its deadline.
func (t *transfer) afterWrite(err error) {
	if errors.Is(err, os.ErrDeadlineExceeded) {
		t.stalledPart.CompareAndSwap(stalledNothing, stalledResponse)
	}
}

// finish runs when the handler has returned. The server then sends what is
// still buffered, which gets the stall limit like any other write. It also
// writes the one line to the log for a request that a stall ended.
func (t *transfer) finish(log *slog.Logger, r *http.Request) {
	t.beforeWrite()
	var part string
	switch t.stalledPart.Load() {
	case stalledRequestBody:
		part = "request body"
	case stalledResponse:
		part = "response"
	default:
		return
	}
	// The client's doing, and nothing the agent did wrong: info, not warn.
	log.Info("a transfer stood still and the request was ended",
		"method", r.Method, "path", r.URL.Path, "stalled", part,
		"stall_timeout_seconds", t.stall.Seconds())
}

// guardedBody is the request body as the handlers read it.
type guardedBody struct {
	io.ReadCloser
	t *transfer
}

func (b *guardedBody) Read(buffer []byte) (int, error) {
	b.t.beforeRead()
	n, err := b.ReadCloser.Read(buffer)
	return n, b.t.afterRead(err)
}

// Close closes the body as the guard does when the response starts, so
// that what the server reads of the rest has the stall limit.
func (b *guardedBody) Close() error {
	return b.t.closeBody()
}

// guardedWriter is the response as the handlers write it.
//
// It has the methods of http.ResponseWriter and no more. In particular it
// has no ReadFrom: io.Copy would use the connection's own, which copies a
// whole file under the one deadline set before it, and a long download
// would be ended although its bytes kept moving. Without it io.Copy writes
// in pieces, and each piece gets its own deadline.
type guardedWriter struct {
	http.ResponseWriter
	t *transfer
}

func (w *guardedWriter) Write(data []byte) (int, error) {
	w.t.beforeWrite()
	n, err := w.ResponseWriter.Write(data)
	w.t.afterWrite(err)
	return n, err
}

// FlushError is what http.ResponseController.Flush calls, so that a flush
// gets a deadline of its own too.
func (w *guardedWriter) FlushError() error {
	w.t.beforeWrite()
	err := w.t.controller.Flush()
	w.t.afterWrite(err)
	return err
}

// Unwrap lets http.ResponseController reach the writer underneath for what
// the guard does not handle itself.
func (w *guardedWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}
