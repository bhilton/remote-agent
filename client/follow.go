package client

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
)

// Events of a followed file.
const (
	// FollowFound: a file is followed from now on. File is its number in
	// this stream, Path its name and Offset where its content is delivered
	// from.
	FollowFound = "found"
	// FollowData: Data holds bytes of the file, which belong at Offset.
	FollowData = "data"
	// FollowRenamed: the file has the new name Path and is still followed.
	FollowRenamed = "renamed"
	// FollowRotated: the file lost its name to another file. It was
	// delivered to its end, which is at Offset, and nothing more comes for
	// it.
	FollowRotated = "rotated"
	// FollowTruncated: the file no longer holds what was delivered. It
	// became shorter, or it was emptied and written anew. Its content is
	// delivered again from offset zero.
	FollowTruncated = "truncated"
	// FollowRemoved: the file was removed. It was delivered to its end,
	// which is at Offset, and nothing more comes for it.
	FollowRemoved = "removed"
	// FollowLost: the file that the cursor knew as Path cannot be found any
	// more, or no longer holds what the cursor counted as delivered, so what
	// it held past Offset cannot be delivered.
	FollowLost = "lost"
	// FollowError: Message explains a problem. A path error without a
	// file number can precede recovery of a saved position. Commit the
	// whole batch with its cursor, including progress on other files.
	// A failed read is retried on the next pass unless the file is
	// ending after rotation or removal.
	FollowError = "error"
)

const (
	// maxFrameLine bounds one line of a follow stream. The longest line is
	// a cursor, which grows with the number of followed files.
	maxFrameLine = 4 << 20
	// maxFrameData bounds the bytes of one data frame, so that a faulty
	// server cannot make the client reserve memory without end.
	maxFrameData = 16 << 20
)

// FollowOptions says what to follow.
type FollowOptions struct {
	// Paths are absolute paths on the agent's machine. Each may hold the
	// wildcards "*", "?" and "[a-z]". At least one is needed.
	Paths []string
	// Cursor is the Cursor of the last batch of an earlier stream. Empty
	// starts every file from its beginning unless StartAtEnd is set.
	Cursor string
	// Once ends the stream after collecting current data or the end cursor.
	Once bool
	// StartAtEnd requests start=end. Set Once and leave Cursor empty.
	// Wait for normal completion without FollowError before triggering work.
	// Resume with the returned cursor and StartAtEnd false so intervening
	// appends are delivered. Each file has its own observation time.
	StartAtEnd bool
	// HeartbeatSeconds requests a cursor after 1 to 300 quiet seconds.
	// Zero uses the default (15 seconds). Leave it zero for Once.
	HeartbeatSeconds int64
}

// FollowEvent is one thing the agent says about a followed file.
type FollowEvent struct {
	// Event is one of the Follow constants. Later versions of the agent add
	// events; skip the ones you do not know.
	Event string `json:"event"`
	// File is the number of the file within this stream, from one on. It is
	// zero for an event that is about no followed file.
	File int `json:"file"`
	// Path is the name of the file, for the events that carry one.
	Path string `json:"path"`
	// Offset is the place in the file that the event is about.
	Offset int64 `json:"offset"`
	// Data is the bytes of a FollowData event.
	Data []byte `json:"-"`
	// Message explains a FollowError, for people.
	Message string `json:"message"`
}

// FollowBatch is a group of events with the cursor that stands after them.
type FollowBatch struct {
	// Events are in send order. Data from different files can interleave,
	// including a rotated file and its replacement. A batch that
	// only tells that the agent is still there has none.
	Events []FollowEvent
	// Cursor is where to go on after these events: pass it as
	// FollowOptions.Cursor of the next stream.
	Cursor string
}

// FollowStream is an open follow request.
type FollowStream struct {
	body   io.ReadCloser
	reader *bufio.Reader
}

// Follow follows the files that match the paths (GET /v1/follow).
// By default it delivers existing content and appends through renames,
// rotation, truncation and removal, and picks up files that appear later.
// The caller closes the stream.
//
// The agent keeps nothing about a client. To go on after a stream that
// ended with an error, call Follow again with the Cursor of the last batch
// that Next returned; the agent then goes on after that batch. This also
// holds after the agent was restarted.
//
// Following is made for files that are only appended to. A file that held a
// followed name only between two looks of the agent, or only while no
// stream was open, is not seen under that name: to not miss a rotated file,
// let a path match the names that rotation gives, "app.log*" and not
// "app.log".
func (c *Client) Follow(ctx context.Context, opts FollowOptions) (*FollowStream, error) {
	query := url.Values{"path": opts.Paths}
	if opts.Cursor != "" {
		query.Set("cursor", opts.Cursor)
	}
	if opts.Once {
		query.Set("once", "true")
	}
	if opts.StartAtEnd {
		query.Set("start", "end")
	}
	if opts.HeartbeatSeconds != 0 {
		query.Set("heartbeat_seconds", strconv.FormatInt(opts.HeartbeatSeconds, 10))
	}
	body, err := c.stream(ctx, "/v1/follow", query, nil, "application/vnd.remote-agent.follow")
	if err != nil {
		return nil, err
	}
	return &FollowStream{body: body, reader: bufio.NewReader(body)}, nil
}

// Close ends the stream.
func (s *FollowStream) Close() error {
	return s.body.Close()
}

// frame is one line of the stream.
type frame struct {
	FollowEvent
	Len    int    `json:"len"`
	Cursor string `json:"cursor"`
}

// Next waits for the next batch. When quiet the agent repeats the cursor
// after the requested interval, subject to scheduling and I/O delays.
//
// A batch is returned whole or not at all. When the stream breaks in the
// middle of one, Next returns an error and drops the part it has, because
// the agent delivers that batch again from the cursor before it. Next
// returns io.EOF when a stream with Once has delivered everything; a stream
// without Once never ends that way.
func (s *FollowStream) Next() (*FollowBatch, error) {
	batch := &FollowBatch{}
	for {
		next, err := s.readFrame()
		if errors.Is(err, io.EOF) && len(batch.Events) > 0 {
			return nil, io.ErrUnexpectedEOF
		}
		if err != nil {
			return nil, err
		}
		if next.Event == "cursor" {
			batch.Cursor = next.Cursor
			return batch, nil
		}
		batch.Events = append(batch.Events, next.FollowEvent)
	}
}

// readFrame reads one line and the bytes that belong to it. It returns
// io.EOF only when the stream ends between two frames.
func (s *FollowStream) readFrame() (*frame, error) {
	line, err := readLine(s.reader)
	if err != nil {
		return nil, err
	}
	var next frame
	if err := json.Unmarshal(line, &next); err != nil {
		return nil, fmt.Errorf("client: follow: a frame is not valid: %w", err)
	}
	if next.Len < 0 || next.Len > maxFrameData {
		return nil, fmt.Errorf("client: follow: a frame announces %d bytes", next.Len)
	}
	if next.Len > 0 {
		next.Data = make([]byte, next.Len)
		if _, err := io.ReadFull(s.reader, next.Data); err != nil {
			return nil, unexpected(err)
		}
	}
	return &next, nil
}

// readLine reads through the next line feed. A line that fits in the reader
// borrows its buffer, so callers must decode it before reading again.
func readLine(reader *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		part, err := reader.ReadSlice('\n')
		if len(part) > maxFrameLine-len(line) {
			return nil, errors.New("client: follow: a frame line is too long")
		}
		if err == nil && line == nil {
			return part, nil
		}
		line = append(line, part...)
		switch {
		case err == nil:
			return line, nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF) && len(line) == 0:
			return nil, io.EOF
		}
		return nil, unexpected(err)
	}
}

// unexpected turns the end of the stream inside a frame into the error for
// a stream that broke off.
func unexpected(err error) error {
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}
