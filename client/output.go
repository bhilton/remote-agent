package client

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
)

// Stream names one of the standard output streams of a process.
type Stream string

// The streams of a process.
const (
	// Stdout is the standard output.
	Stdout Stream = "stdout"
	// Stderr is the standard error.
	Stderr Stream = "stderr"
)

// OutputOptions says which part of a captured stream to read.
type OutputOptions struct {
	// Offset is the number of bytes to leave out at the start.
	Offset int64
	// Follow keeps the read open: bytes arrive as the process writes them,
	// and the read ends when the process has finished and everything was
	// delivered.
	Follow bool
}

// ProcessOutput reads the captured output of a process
// (GET /v1/processes/{id}/stdout or stderr). The caller closes the returned
// reader. The bytes are exactly what the process wrote.
//
// Without Follow the reader delivers what was captured when the request
// arrived. With Follow it ends with io.EOF only when the process has
// finished and every byte was delivered; if the connection breaks before
// that, Read returns another error. To resume, call ProcessOutput again with
// Offset set to the number of bytes read so far.
func (c *Client) ProcessOutput(ctx context.Context, id string, stream Stream, opts OutputOptions) (io.ReadCloser, error) {
	query := url.Values{}
	if opts.Offset != 0 {
		query.Set("offset", strconv.FormatInt(opts.Offset, 10))
	}
	if opts.Follow {
		query.Set("follow", "true")
	}
	path := "/v1/processes/" + url.PathEscape(id) + "/" + string(stream)
	response, err := c.send(ctx, http.MethodGet, path, query, nil, "application/octet-stream")
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		defer response.Body.Close()
		body, err := io.ReadAll(io.LimitReader(response.Body, maxJSONBody))
		if err != nil {
			return nil, fmt.Errorf("client: GET %s: reading the response: %w", path, err)
		}
		return nil, errorFromResponse(response.StatusCode, body)
	}
	return response.Body, nil
}
