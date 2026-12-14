package client

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"unicode/utf8"
)

// FollowOutputOptions selects where framed output starts and how often
// the agent reports that the stream is quiet.
type FollowOutputOptions struct {
	// Offset is the number of captured bytes to skip.
	Offset int64
	// HeartbeatSeconds is the quiet interval from 1 to 300. Zero selects 15.
	HeartbeatSeconds int64
}

// OutputEvent describes one complete frame of captured output.
type OutputEvent struct {
	// Event is OutputData or OutputHeartbeat.
	Event string
	// Offset is the position of the first byte of Data for OutputData.
	Offset int64
	// Data contains up to 64 KiB of output, absent for a heartbeat.
	Data []byte
}

const (
	// OutputData carries captured bytes.
	OutputData = "data"
	// OutputHeartbeat reports a quiet stream without advancing the offset.
	OutputHeartbeat = "heartbeat"
)

// OutputStream follows one captured stream until the process finishes.
type OutputStream struct {
	body   io.ReadCloser
	reader *bufio.Reader
	offset int64
}

// FollowOutput follows captured stdout or stderr with application heartbeats.
// Close the returned stream when done. The caller sets its own timeout.
func (c *Client) FollowOutput(ctx context.Context, id string, stream Stream, opts FollowOutputOptions) (*OutputStream, error) {
	path := "/v1/processes/" + url.PathEscape(id) + "/" + string(stream)
	if opts.HeartbeatSeconds == 0 {
		opts.HeartbeatSeconds = 15
	}
	query := url.Values{"follow": {"true"}, "heartbeat_seconds": {strconv.FormatInt(opts.HeartbeatSeconds, 10)}}
	if opts.Offset != 0 {
		query.Set("offset", strconv.FormatInt(opts.Offset, 10))
	}
	const media = "application/vnd.remote-agent.output"
	response, err := c.send(ctx, http.MethodGet, path, query, nil, media, "")
	if err != nil {
		return nil, err
	}
	// A proxy can return conflicting types or a stream even on error.
	// Only read an error body when it is unambiguously JSON.
	contentType := response.Header.Get("Content-Type")
	typ, _, err := mime.ParseMediaType(contentType)
	validType := err == nil && len(response.Header.Values("Content-Type")) == 1
	if response.StatusCode >= 400 {
		if !validType || typ != "application/json" {
			response.Body.Close()
			return nil, errorFromResponse(response.StatusCode, nil)
		}
		_, err := decodeJSON(response, http.MethodGet, path, nil)
		return nil, err
	}
	// A raw stream may begin with what looks like a valid frame.
	if response.StatusCode != http.StatusOK || !validType || typ != media {
		response.Body.Close()
		return nil, fmt.Errorf("client: follow output: unexpected HTTP %d with Content-Type %q", response.StatusCode, contentType)
	}
	return &OutputStream{body: response.Body, reader: bufio.NewReader(response.Body), offset: opts.Offset}, nil
}

// Next returns a complete event or io.EOF after normal completion. On
// interruption, resume from the requested offset plus data bytes kept.
func (s *OutputStream) Next() (*OutputEvent, error) {
	for {
		line, err := readLine(s.reader)
		if err != nil {
			return nil, err
		}
		event, n, err := parseOutputLine(line, s.offset)
		if err != nil {
			return nil, err
		}
		if event == OutputHeartbeat {
			return &OutputEvent{Event: event}, nil
		}
		if event != OutputData {
			if _, err := io.CopyN(io.Discard, s.reader, int64(n)); err != nil {
				return nil, unexpected(err)
			}
			continue
		}
		data := make([]byte, n)
		if _, err := io.ReadFull(s.reader, data); err != nil {
			return nil, unexpected(err)
		}
		result := &OutputEvent{Event: event, Offset: s.offset, Data: data}
		s.offset += int64(n)
		return result, nil
	}
}

// Keep field names case sensitive and distinguish a missing offset from zero.
func parseOutputLine(line []byte, expected int64) (string, int, error) {
	var fields map[string]json.RawMessage
	var event string
	if !utf8.Valid(line) || json.Unmarshal(line, &fields) != nil || json.Unmarshal(fields["event"], &event) != nil || event == "" {
		return "", 0, errors.New("client: follow output: invalid event header")
	}
	var n int
	if raw, ok := fields["len"]; ok && (json.Unmarshal(raw, &n) != nil || n < 1 || n > 65536) {
		return "", 0, errors.New("client: follow output: invalid payload length")
	}
	var offset *int64
	if raw, ok := fields["offset"]; ok && (json.Unmarshal(raw, &offset) != nil || offset == nil || *offset < 0) {
		return "", 0, errors.New("client: follow output: invalid offset")
	}
	switch event {
	case OutputHeartbeat:
		if n != 0 || offset != nil {
			return "", 0, errors.New("client: follow output: heartbeat with length or offset")
		}
	case OutputData:
		if offset == nil || *offset != expected || n == 0 || expected > math.MaxInt64-int64(n) {
			return "", 0, fmt.Errorf("client: follow output: invalid data frame at offset %d", expected)
		}
	}
	return event, n, nil
}

// Close stops following output without affecting the remote process.
func (s *OutputStream) Close() error { return s.body.Close() }
