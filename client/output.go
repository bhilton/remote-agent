package client

import (
	"context"
	"io"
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
	// and the read ends after the process finishes and the captured bytes
	// have been delivered.
	Follow bool
}

// ProcessOutput reads the captured output of a process
// (GET /v1/processes/{id}/stdout or stderr). The caller closes the returned
// reader. The file holds the captured bytes. Only the writer sees a failed
// write, so a successful read cannot establish that capture was complete.
//
// Without Follow the reader delivers what was captured when the request
// arrived. With Follow it ends with io.EOF only when the process has
// finished and the agent has delivered the bytes from Offset through the
// end of the file it sees at that point. If the connection breaks early,
// Read returns another error. To resume, add the number of bytes read to
// Offset and call ProcessOutput again.
func (c *Client) ProcessOutput(ctx context.Context, id string, stream Stream, opts OutputOptions) (io.ReadCloser, error) {
	query := url.Values{}
	if opts.Offset != 0 {
		query.Set("offset", strconv.FormatInt(opts.Offset, 10))
	}
	if opts.Follow {
		query.Set("follow", "true")
	}
	path := "/v1/processes/" + url.PathEscape(id) + "/" + string(stream)
	return c.stream(ctx, path, query, nil, "application/octet-stream")
}
