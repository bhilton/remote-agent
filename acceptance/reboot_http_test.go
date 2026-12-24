//go:build !acceptance_bundle

package acceptance

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"time"

	"github.com/bhilton/remote-agent/client"
)

type rebootTransport struct {
	api  *apiDocument
	next http.RoundTripper
}

var (
	invalidReply   = errors.New("response violates OpenAPI")
	oversizedReply = errors.New("response exceeds evidence limit")
)

func (c rebootCase) newClient() (*client.Client, error) {
	api, err := loadAPIDocument()
	if err != nil {
		return nil, err
	}
	// Reusing a connection lets net/http replay GETs outside our attempt count.
	tr := &http.Transport{TLSClientConfig: c.tls, DisableKeepAlives: true, DisableCompression: true}
	if c.socket != "" {
		tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, "unix", c.socket)
		}
	}
	return client.New(c.url, client.WithHTTPClient(&http.Client{Transport: rebootTransport{api, tr},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}))
}

// RoundTrip returns violations to the case so a simulated violation can be tested.
func (tr rebootTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := tr.next.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	const limit = 1 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		// A truncated error body cannot turn a known HTTP error into a retryable read.
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, fmt.Errorf("HTTP %d: incomplete response", resp.StatusCode)
		}
		return nil, err
	}
	if len(body) > limit {
		return nil, oversizedReply
	}
	// Validation errors can contain the entire response, including workload data.
	if resp.Header.Get("Content-Type") == byteStream {
		if req.Method != http.MethodGet || req.URL.Path != "/v1/files/content" ||
			tr.api.checkStream(req, resp.StatusCode, byteStream) != nil {
			return nil, invalidReply
		}
	} else if !json.Valid(body) || tr.api.check(req, resp.StatusCode, resp.Header, body) != nil {
		return nil, invalidReply
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	return resp, nil
}

func boundedObservation(s string) string {
	if len(s) > 512 {
		return s[:512] + "..."
	}
	return s
}

func diagnostic(err error) string {
	if err == nil {
		return ""
	}
	if e, ok := errors.AsType[*client.Error](err); ok {
		return fmt.Sprintf("HTTP %d %s", e.StatusCode, boundedObservation(e.Code))
	}
	return boundedObservation(err.Error())
}

func transientRebootError(err error) bool {
	if errors.Is(err, context.Canceled) {
		return false
	}
	if dns, ok := errors.AsType[*net.DNSError](err); ok {
		return dns.Timeout() || dns.IsTemporary
	}
	if n, ok := errors.AsType[net.Error](err); ok && n.Timeout() {
		return true
	}
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, context.DeadlineExceeded) || socketInterrupted(err)
}

func rebootRead[T any](ctx context.Context, r *rebootRun, op string, recovering bool, read func(context.Context) (*T, error)) (*T, bool) {
	for delay := time.Second; ctx.Err() == nil; delay = min(10*time.Second, 2*delay) {
		r.attempts++
		attempt, cancel := context.WithTimeout(ctx, r.request)
		value, err := read(attempt)
		if err == nil {
			err = attempt.Err()
		}
		cancel()
		if recovering && errors.Is(err, invalidReply) {
			r.result.classification = "failed"
		}
		if _, ok := errors.AsType[*tls.CertificateVerificationError](err); ok || isCertificateError(err) {
			r.result.classification = "infrastructure_error"
		}
		recorded := r.record("request", map[string]any{"operation": op, "error": diagnostic(err)})
		if !recorded || err == nil {
			// Judge an observed violation even if the journal just failed.
			return value, err == nil
		}
		if !recovering || !transientRebootError(err) {
			break
		}
		if !rebootPause(ctx, delay) {
			break
		}
	}
	return nil, false
}

func isCertificateError(err error) bool {
	_, unknown := errors.AsType[x509.UnknownAuthorityError](err)
	_, invalid := errors.AsType[x509.CertificateInvalidError](err)
	_, name := errors.AsType[x509.HostnameError](err)
	return unknown || invalid || name || errors.Is(err, errAgentMismatch)
}

func rebootPause(ctx context.Context, delay time.Duration) bool {
	pause := min(10*time.Second, time.Duration(float64(delay)*(.9+.2*rand.Float64())))
	select {
	case <-ctx.Done():
		return false
	case <-time.After(pause):
	}
	return true
}
