package acceptance

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"testing"
	"time"
)

// checkedTransport sends requests and checks every response against
// api/openapi.yaml. A response that differs fails the case that caused it.
//
// It reads the whole body of a JSON response before it returns the response.
// A stream, such as followed output, can stay open for as long as a process
// runs, so its body is handed on unread; its status and content type are
// checked. The bytes of a file or an archive have no schema to check
// against. The frames of a follow response have one, and they are checked as
// the case reads them.
type checkedTransport struct {
	report   failureReporter
	api      *apiDocument
	next     http.RoundTripper
	base     context.Context
	fallback time.Duration
}

// failureReporter is the part of testing.T that the transport uses.
type failureReporter interface {
	Errorf(format string, args ...any)
}

// newCheckedTransport returns the transport that every request of the suite
// goes through: the client package and the cases' own requests both use it.
//
// Each one keeps connections of its own, so that closing its idle
// connections closes the ones to its agent and no others.
func newCheckedTransport(t *testing.T, cfg *tls.Config, fallback time.Duration) *checkedTransport {
	t.Helper()
	api, err := loadAPIDocument()
	if err != nil {
		t.Fatalf("loading the API description: %v", err)
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = cfg
	if limit := time.Duration(*requestLimit); limit > 0 {
		transport.DialContext = (&net.Dialer{Timeout: limit, KeepAlive: 30 * time.Second}).DialContext
		transport.TLSHandshakeTimeout = limit
	}
	return &checkedTransport{report: t, api: api, next: transport, base: caseContext(t), fallback: fallback}
}

// CloseIdleConnections passes the request on to the transport that holds
// the connections. http.Client looks for this method, and without it
// Client.CloseIdleConnections does nothing and says nothing.
func (c *checkedTransport) CloseIdleConnections() {
	if next, ok := c.next.(interface{ CloseIdleConnections() }); ok {
		next.CloseIdleConnections()
	}
}

// RoundTrip implements http.RoundTripper.
func (c *checkedTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if c.base == nil {
		return c.checked(request)
	}
	// Preserve caller cancellation and values even when the case supplies
	// the earlier deadline. Keep both active until the stream is closed.
	ctx := request.Context()
	release := func() {}
	if d, ok := c.base.Deadline(); ok {
		ctx, release = context.WithDeadline(ctx, d)
	}
	w := observeOnce(ctx, *requestLimit, c.fallback)
	stop := context.AfterFunc(c.base, w.cancel)
	finish := func() { stop(); w.cancel(); release() }
	if c.base.Err() != nil {
		w.cancel()
	}
	resp, err := c.checked(request.WithContext(w.ctx))
	if w.expired() {
		if resp != nil {
			resp.Body.Close()
		}
		cause := w.ctx.Err()
		if cause == nil {
			cause = context.DeadlineExceeded
		}
		err = fmt.Errorf("%w (last error: %v)", cause, err)
	}
	if err != nil {
		defer finish()
		if interrupted(err) {
			return nil, fmt.Errorf("%s %s (%s): %w", request.Method, request.URL.Path, w, err)
		}
		return nil, err
	}
	if !isStream(resp.Header.Get("Content-Type")) {
		finish()
		return resp, nil
	}
	resp.Body = &observedBody{ReadCloser: resp.Body, w: w, finish: finish, name: request.Method + " " + request.URL.Path}
	return resp, nil
}

type observedBody struct {
	io.ReadCloser
	w      *observation
	finish func()
	name   string
}

func (b *observedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && interrupted(err) {
		err = fmt.Errorf("%s (%s): %w", b.name, b.w, err)
	}
	return n, err
}

func (b *observedBody) Close() error {
	b.finish()
	return b.ReadCloser.Close()
}

func (c *checkedTransport) checked(request *http.Request) (*http.Response, error) {
	response, err := c.next.RoundTrip(request)
	if err != nil {
		return nil, err
	}
	if contentType := response.Header.Get("Content-Type"); isStream(contentType) {
		if err := c.api.checkStream(request, response.StatusCode, contentType); err != nil {
			c.report.Errorf("%s %s: the stream (status %d) does not match api/openapi.yaml: %v",
				request.Method, request.URL.Path, response.StatusCode, err)
		}
		if contentType == followStream || contentType == outputStream {
			offset, _ := strconv.ParseInt(request.URL.Query().Get("offset"), 10, 64)
			response.Body = &frameChecker{contentType: contentType, offset: offset, body: response.Body, api: c.api, report: c.report, name: request.Method + " " + request.URL.Path}
		}
		return response, nil
	}
	body, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if err != nil {
		return nil, err
	}
	response.Body = io.NopCloser(bytes.NewReader(body))
	if err := c.api.check(request, response.StatusCode, response.Header, body); err != nil {
		c.report.Errorf("%s %s: the response (status %d, body %q) does not match api/openapi.yaml: %v",
			request.Method, request.URL.Path, response.StatusCode, body, err)
	}
	return response, nil
}

// frameChecker hands on the body of a follow response and checks every
// frame line that passes through it against its event schema. It
// reports the first line that differs and checks nothing after it, because
// the place of the next line is not known then.
type frameChecker struct {
	body        io.ReadCloser
	api         *apiDocument
	report      failureReporter
	name        string
	contentType string
	offset      int64

	line   []byte // the part of a frame line read so far
	skip   int    // raw bytes still to pass before the next line
	failed bool
}

// Read implements io.Reader.
func (f *frameChecker) Read(p []byte) (int, error) {
	n, err := f.body.Read(p)
	f.look(p[:n])
	if err == io.EOF && !f.failed && (len(f.line) > 0 || f.skip > 0) {
		f.failed = true
		f.report.Errorf("%s: response ended inside a frame", f.name)
	}
	return n, err
}

// Close implements io.Closer.
func (f *frameChecker) Close() error {
	return f.body.Close()
}

// look takes the next bytes of the response.
func (f *frameChecker) look(data []byte) {
	for len(data) > 0 && !f.failed {
		if f.skip > 0 {
			passed := min(f.skip, len(data))
			f.skip -= passed
			data = data[passed:]
			continue
		}
		end := bytes.IndexByte(data, '\n')
		if end < 0 {
			f.line = append(f.line, data...)
			return
		}
		f.line = append(f.line, data[:end]...)
		data = data[end+1:]
		f.checkLine()
	}
}

// checkLine checks the line that is complete now.
func (f *frameChecker) checkLine() {
	following, err := f.api.checkFrame(f.contentType, f.line, f.offset)
	if err != nil {
		f.failed = true
		f.report.Errorf("%s: the frame %q does not match api/openapi.yaml: %v", f.name, f.line, err)
	}
	f.skip = following
	f.offset += int64(following)
	f.line = f.line[:0]
}
