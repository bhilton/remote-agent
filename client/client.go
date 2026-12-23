// Package client is the Go client for the remote-agent API under /v1.
//
// It needs no external modules. Neither this package nor /v1
// carries a compatibility promise before the first release.
//
//	c, err := client.New("http://127.0.0.1:8443")
//	if err != nil { ... }
//	info, err := c.Agent(ctx)
//	if err != nil { ... }
//
// Verify the assigned target, version, boot mode and readiness before
// starting work. Keep both IDs unchanged on an uncertain submission.
//
//	opts := client.ProcessOptions{Wait: true}
//	p, _, err := c.StartProcess(ctx, client.StartRequest{
//		ExpectedInstanceID: info.InstanceID,
//		RequestID:          requestID, // deduplicates while this target retains the record
//		Argv:               []string{"/opt/tests/run", "--suite", "smoke"},
//	}, opts)
//	for err == nil && p.State != client.StateFinished {
//		p, err = c.Process(ctx, p.ID, opts)
//	}
//
// Files are named by absolute paths on the agent's machine. Following the
// logs a process writes, across lost connections:
//
//	cursor := ""
//	for {
//		stream, err := c.Follow(ctx, client.FollowOptions{Paths: []string{"/var/log/tests/*.log"}, Cursor: cursor})
//		if err != nil { ... }
//		for {
//			batch, err := stream.Next()
//			if err != nil { break } // ask again, from the cursor
//			handle(batch.Events)
//			cursor = batch.Cursor
//		}
//		stream.Close()
//	}
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strings"
)

// Bound JSON reads even when a faulty server omits Content-Length.
// One accepted process can exceed the ordinary page budget (ADR 0039).
const (
	maxJSONBody    = 16 << 20
	maxProcessBody = 50 << 20
)

// Client calls one agent. It is safe for use by several goroutines.
type Client struct {
	base *url.URL
	http *http.Client
}

// Option changes how a Client is built.
type Option func(*Client)

// WithHTTPClient makes the Client send its requests through hc. Use it to set
// timeouts, TLS credentials or a custom transport. The default is
// http.DefaultClient.
func WithHTTPClient(hc *http.Client) Option {
	return func(c *Client) { c.http = hc }
}

// New returns a Client for the agent at baseURL, for example
// "http://127.0.0.1:8443". The URL names the agent, without the /v1 path.
func New(baseURL string, opts ...Option) (*Client, error) {
	base, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("client: base URL: %w", err)
	}
	if (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return nil, fmt.Errorf("client: base URL %q must start with http:// or https:// and name a host", baseURL)
	}
	c := &Client{base: base, http: http.DefaultClient}
	for _, opt := range opts {
		opt(c)
	}
	return c, nil
}

// getJSON sends a GET request for path and decodes a 200 response into out.
// Any other status is returned as an *Error.
func (c *Client) getJSON(ctx context.Context, path string, query url.Values, out any) error {
	_, err := c.doJSON(ctx, http.MethodGet, path, query, nil, out)
	return err
}

// doJSON sends a request, with body as its JSON body when body is not nil,
// and decodes a response with a success status into out, unless out is nil.
// It returns that status. Any other status is returned as an *Error.
func (c *Client) doJSON(ctx context.Context, method, path string, query url.Values, body, out any) (int, error) {
	var content io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return 0, fmt.Errorf("client: %s %s: encoding the request: %w", method, path, err)
		}
		content = bytes.NewReader(encoded)
	}
	response, err := c.send(ctx, method, path, query, content, "application/json", "application/json")
	if err != nil {
		return 0, err
	}
	return decodeJSON(response, method, path, out)
}

// decodeJSON reads a response to its end and decodes a success into out,
// unless out is nil. It returns the status of a success, and any other
// status as an *Error.
func decodeJSON(response *http.Response, method, path string, out any) (int, error) {
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return 0, readResponseError(response, method, path)
	}
	limit := maxJSONBody
	switch out.(type) {
	case *Process, *ProcessPage:
		limit = maxProcessBody
	}
	data, err := readJSONBody(response.Body, limit)
	if err != nil {
		return 0, fmt.Errorf("client: %s %s: reading the response: %w", method, path, err)
	}
	if out == nil {
		return response.StatusCode, nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return 0, fmt.Errorf("client: %s %s: decoding the response: %w", method, path, err)
	}
	return response.StatusCode, nil
}

type jsonBodyTooLarge int

// Error reports the byte limit that the response exceeded.
func (limit jsonBodyTooLarge) Error() string {
	return fmt.Sprintf("JSON response exceeds %d bytes", limit)
}

// Read one byte beyond the budget so a valid JSON prefix cannot hide
// overflow and a truncated document is not mistaken for malformed JSON.
func readJSONBody(r io.Reader, limit int) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, int64(limit)+1))
	if len(data) > limit {
		return nil, jsonBodyTooLarge(limit)
	}
	return data, err
}

func readResponseError(response *http.Response, method, path string) error {
	data, err := readJSONBody(response.Body, maxJSONBody)
	if _, oversized := err.(jsonBodyTooLarge); oversized {
		return &Error{StatusCode: response.StatusCode, Message: err.Error()}
	}
	if err != nil {
		return fmt.Errorf("client: %s %s: reading the response: %w", method, path, err)
	}
	return errorFromResponse(response.StatusCode, data)
}

// stream sends a request whose answer is read as it arrives, and returns
// the body of a success. The caller closes it. Any other status is returned
// as an *Error.
func (c *Client) stream(ctx context.Context, path string, query url.Values, header http.Header, accept string) (io.ReadCloser, error) {
	response, err := c.sendWithHeader(ctx, http.MethodGet, path, query, nil, accept, "", header)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusPartialContent {
		defer response.Body.Close()
		return nil, readResponseError(response, http.MethodGet, path)
	}
	return response.Body, nil
}

// send sends a request and returns the response as it arrives. The caller
// closes its body. contentType describes the body and is left out without
// one.
func (c *Client) send(ctx context.Context, method, path string, query url.Values, body io.Reader, accept, contentType string) (*http.Response, error) {
	return c.sendWithHeader(ctx, method, path, query, body, accept, contentType, nil)
}

func (c *Client) sendWithHeader(ctx context.Context, method, path string, query url.Values, body io.Reader, accept, contentType string, header http.Header) (*http.Response, error) {
	target := c.base.JoinPath(path)
	target.RawQuery = query.Encode()
	request, err := http.NewRequestWithContext(ctx, method, target.String(), body)
	if err != nil {
		return nil, fmt.Errorf("client: %w", err)
	}
	maps.Copy(request.Header, header)
	request.Header.Set("Accept", accept)
	if body != nil {
		request.Header.Set("Content-Type", contentType)
	}
	response, err := c.http.Do(request)
	if err != nil {
		return nil, fmt.Errorf("client: %w", err)
	}
	return response, nil
}

// Error is an error response from the agent.
type Error struct {
	// StatusCode is the HTTP status.
	StatusCode int
	// Code is the agent's stable error code, such as "not_found". It is
	// empty when the response was not in the agent's error format, for
	// example when it came from a proxy.
	Code string
	// Message is the agent's explanation, for people.
	Message string
}

// Error implements the error interface.
func (e *Error) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("agent: HTTP %d: %s", e.StatusCode, e.Message)
	}
	return fmt.Sprintf("agent: %s (HTTP %d): %s", e.Code, e.StatusCode, e.Message)
}

// errorFromResponse builds an *Error from a response that is not a success.
func errorFromResponse(status int, body []byte) *Error {
	var parsed struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil || parsed.Error.Code == "" {
		message := strings.TrimSpace(string(body))
		if message == "" {
			message = http.StatusText(status)
		}
		return &Error{StatusCode: status, Message: message}
	}
	return &Error{StatusCode: status, Code: parsed.Error.Code, Message: parsed.Error.Message}
}
