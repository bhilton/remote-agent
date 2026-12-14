package server

import (
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"time"
)

// getOutput returns the handler of GET /v1/processes/{id}/stdout or stderr:
// the captured bytes from "offset" on. With follow=true the response stays
// open and carries bytes as the process writes them, until the process has
// finished and everything was sent (ADR 0012).
func (a *api) getOutput(stream string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		query, err := queryOf(r, "offset", "follow", "heartbeat_seconds")
		if err != nil {
			a.fail(w, err)
			return
		}
		offset, err := integerParameter(query, "offset", 0, 0, math.MaxInt64)
		if err != nil {
			a.fail(w, err)
			return
		}
		follow, err := booleanParameter(query, "follow")
		if err != nil {
			a.fail(w, err)
			return
		}
		interval, err := heartbeatInterval(query, follow, 0)
		if err != nil {
			a.fail(w, err)
			return
		}
		a.sendOutput(w, r, stream, offset, follow, interval)
	}
}

func (a *api) sendOutput(w http.ResponseWriter, r *http.Request, stream string, offset int64, follow bool, interval time.Duration) {
	output, err := a.processes.Output(r.PathValue("id"), stream)
	if err != nil {
		a.fail(w, err)
		return
	}
	size, err := output.Size()
	if err != nil {
		a.fail(w, err)
		return
	}
	if offset > size {
		// Output is only ever appended to, so an offset past the end is
		// one the client never received bytes up to.
		a.fail(w, &apiError{
			status:  http.StatusRequestedRangeNotSatisfiable,
			code:    codeOffsetOutOfRange,
			message: "offset " + strconv.FormatInt(offset, 10) + " is past the end of the output, which has " + strconv.FormatInt(size, 10) + " bytes",
		})
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	if interval > 0 {
		w.Header().Set("Content-Type", "application/vnd.remote-agent.output")
		err = followOutput(w, func(flush func()) error {
			frames := &outputFrames{w: w, offset: offset, last: time.Now(), interval: interval, flush: flush}
			return output.Follow(r.Context(), frames, offset, flush, frames.idle)
		})
	} else if follow {
		err = followOutput(w, func(flush func()) error {
			return output.Follow(r.Context(), w, offset, flush, nil)
		})
	} else {
		w.Header().Set("Content-Length", strconv.FormatInt(size-offset, 10))
		err = output.Copy(w, offset, size-offset)
	}
	if err != nil {
		// The status is already sent. Ending the handler this way makes the
		// server cut the connection, so the client sees a response that
		// broke off and not one that looks complete.
		panic(http.ErrAbortHandler)
	}
}

// followOutput sends the response headers at once, so that the client knows
// the request was accepted before the first byte of output exists, and then
// runs the follower with a function that pushes what was written to the
// client.
func followOutput(w http.ResponseWriter, follow func(flush func()) error) error {
	controller := http.NewResponseController(w)
	w.WriteHeader(http.StatusOK)
	if err := controller.Flush(); err != nil {
		return err
	}
	return follow(func() { _ = controller.Flush() })
}

// outputFrames is written only by the output poller. A blocked poll must
// also delay heartbeats so the client can detect a stalled stream.
type outputFrames struct {
	w        io.Writer
	buffer   [32 << 10]byte
	offset   int64
	last     time.Time
	interval time.Duration
	flush    func()
}

// ReadFrom reuses the copy buffer across polls, even when the file is
// quiet. Hide ReadFrom from CopyBuffer so it cannot call back into itself.
func (f *outputFrames) ReadFrom(r io.Reader) (int64, error) {
	return io.CopyBuffer(struct{ io.Writer }{f}, r, f.buffer[:])
}

func (f *outputFrames) Write(data []byte) (int, error) {
	total := 0
	for len(data) > 0 {
		chunk := data[:min(len(data), 64<<10)]
		if _, err := fmt.Fprintf(f.w, "{\"event\":\"data\",\"offset\":%d,\"len\":%d}\n", f.offset, len(chunk)); err != nil {
			return total, err
		}
		n, err := f.w.Write(chunk)
		total += n
		if err != nil {
			return total, err
		}
		if n != len(chunk) {
			return total, io.ErrShortWrite
		}
		f.offset += int64(n)
		data = data[n:]
	}
	f.last = time.Now()
	return total, nil
}

func (f *outputFrames) idle() error {
	if time.Since(f.last) < f.interval {
		return nil
	}
	if _, err := io.WriteString(f.w, "{\"event\":\"heartbeat\"}\n"); err != nil {
		return err
	}
	f.flush()
	f.last = time.Now()
	return nil
}
