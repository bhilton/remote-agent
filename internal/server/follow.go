package server

import (
	"bufio"
	"encoding/json"
	"net/http"
	"time"

	"github.com/bhilton/remote-agent/internal/follow"
)

const (
	// followInterval is the pause between two looks at followed files
	// while they are quiet (ADR 0033).
	followInterval = 250 * time.Millisecond
	// followContentType is the media type of a follow response: JSON lines
	// with raw bytes in between.
	followContentType = "application/vnd.remote-agent.follow"
)

// frame is one line of a follow response. A frame with Len is followed by
// that many raw bytes.
type frame struct {
	Event   string `json:"event"`
	File    int    `json:"file,omitempty"`
	Path    string `json:"path,omitempty"`
	Offset  *int64 `json:"offset,omitempty"`
	Len     *int   `json:"len,omitempty"`
	Message string `json:"message,omitempty"`
	Cursor  string `json:"cursor,omitempty"`
}

// frameOf returns the line for an event. An offset is there for the kinds
// it means something for, also when it is zero.
func frameOf(event follow.Event) frame {
	line := frame{Event: event.Kind, File: event.File, Path: event.Path, Message: event.Message, Cursor: event.Cursor}
	switch event.Kind {
	case follow.Found, follow.Lost, follow.Rotated, follow.Removed:
		line.Offset = &event.Offset
	case follow.Data:
		length := len(event.Data)
		line.Offset, line.Len = &event.Offset, &length
	}
	return line
}

// writeFrame writes an event as its line and, for data, the bytes.
func writeFrame(w *bufio.Writer, event follow.Event) error {
	line, err := json.Marshal(frameOf(event))
	if err != nil {
		return err
	}
	if _, err := w.Write(append(line, '\n')); err != nil {
		return err
	}
	_, err = w.Write(event.Data)
	return err
}

// followFiles is GET /v1/follow: what is appended to the files that match
// the "path" parameters, as a stream of events, from the "cursor" on
// (ADR 0033). With once=true the response ends after delivering current
// data or recording each file's end for start=end. Otherwise the response
// never ends by itself.
func (a *api) followFiles(w http.ResponseWriter, r *http.Request) {
	query, err := queryOf(r, "path", "cursor", "once", "start", "heartbeat_seconds")
	if err != nil {
		a.failFile(w, err)
		return
	}
	cursor, hasCursor, err := single(query, "cursor")
	if err != nil {
		a.failFile(w, err)
		return
	}
	once, err := booleanParameter(query, "once")
	if err != nil {
		a.failFile(w, err)
		return
	}
	start, hasStart, err := single(query, "start")
	if err != nil {
		a.failFile(w, err)
		return
	}
	if hasStart && (start != "end" || !once || hasCursor) {
		a.failFile(w, invalidRequest("start must be end and requires once=true without a cursor"))
		return
	}
	interval, err := heartbeatInterval(query, !once, 15)
	if err != nil {
		a.failFile(w, err)
		return
	}
	follower, err := follow.New(query["path"], cursor)
	if err != nil {
		a.failFile(w, err)
		return
	}
	defer follower.Close()

	// The headers go out at once, so that the client knows the request was
	// accepted before any file has something to deliver.
	w.Header().Set("Content-Type", followContentType)
	w.WriteHeader(http.StatusOK)
	controller := http.NewResponseController(w)
	buffered := bufio.NewWriter(w)
	flush := func() error {
		if err := buffered.Flush(); err != nil {
			return err
		}
		return controller.Flush()
	}
	if err := flush(); err != nil {
		panic(http.ErrAbortHandler)
	}
	opts := follow.RunOptions{Interval: followInterval, KeepAlive: interval, Once: once, StartAtEnd: hasStart}
	err = follower.Run(r.Context(), opts, func(event follow.Event) error { return writeFrame(buffered, event) }, flush)
	if err != nil {
		// A follow that was not asked to end has no good end. Cutting the
		// connection lets the client tell it from one that is complete.
		panic(http.ErrAbortHandler)
	}
}
