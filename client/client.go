// Package client is the Go client for the remote-agent API under /v1.
//
// It depends only on the standard library. Neither this package nor /v1
// carries a compatibility promise before the first release.
//
//	c, err := client.New("http://127.0.0.1:8443")
//	if err != nil { ... }
//	info, err := c.Agent(ctx)
package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// maxJSONBody bounds how much of a JSON response is read, so that a faulty
// or hostile server cannot make the client hold an unbounded body in memory.
const maxJSONBody = 1 << 20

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
func (c *Client) getJSON(ctx context.Context, path string, out any) error {
	target := c.base.JoinPath(path).String()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return fmt.Errorf("client: %w", err)
	}
	request.Header.Set("Accept", "application/json")
	response, err := c.http.Do(request)
	if err != nil {
		return fmt.Errorf("client: %w", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxJSONBody))
	if err != nil {
		return fmt.Errorf("client: GET %s: reading the response: %w", path, err)
	}
	if response.StatusCode != http.StatusOK {
		return errorFromResponse(response.StatusCode, body)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("client: GET %s: decoding the response: %w", path, err)
	}
	return nil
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
