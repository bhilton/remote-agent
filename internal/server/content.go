package server

import (
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/bhilton/remote-agent/internal/files"
	"github.com/bhilton/remote-agent/internal/follow"
)

// contentFollowInterval is how often a followed file is looked at for new
// bytes, the same as for the captured output of a process (ADR 0033).
const contentFollowInterval = 100 * time.Millisecond

// span is the part of a file that a read delivers.
type span struct {
	start, length int64
	// ranged is true when the client asked with a Range header, and is
	// answered the way that header is answered.
	ranged bool
}

// getFileContent is GET /v1/files/content: the bytes of a file from
// "offset" on, or the bytes that a Range header names. With follow=true the
// response stays open and carries bytes as they are appended (ADR 0032).
func (a *api) getFileContent(w http.ResponseWriter, r *http.Request) {
	query, path, err := fileRequest(r, "offset", "follow")
	if err != nil {
		a.failFile(w, err)
		return
	}
	offset, err := integerParameter(query, "offset", 0, 0, math.MaxInt64)
	if err != nil {
		a.failFile(w, err)
		return
	}
	keepOpen, err := booleanParameter(query, "follow")
	if err != nil {
		a.failFile(w, err)
		return
	}
	requested, err := byteRange(r.Header.Get("Range"))
	if err == nil && requested != nil && (keepOpen || query.Has("offset")) {
		err = invalidRequest("a Range header cannot be combined with offset or follow")
	}
	if err != nil {
		a.failFile(w, err)
		return
	}
	file, size, err := files.OpenRegular(path)
	if err != nil {
		a.failFile(w, err)
		return
	}
	defer file.Close()
	part, ok := spanOf(size, offset, requested)
	if !ok {
		// This header is how a Range request learns the size.
		w.Header().Set("Content-Range", "bytes */"+strconv.FormatInt(size, 10))
		a.fail(w, &apiError{
			status:  http.StatusRequestedRangeNotSatisfiable,
			code:    codeOffsetOutOfRange,
			message: fmt.Sprintf("the file has %d bytes, and the read starts past its end", size),
		})
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	if keepOpen {
		// This never ends well: a file has no end that anyone could know
		// of, so the response lasts until the client closes it, the agent
		// stops, or the file is no longer what it was.
		err = followOutput(w, func(flush func()) error {
			return follow.Tail(r.Context(), file, path, offset, contentFollowInterval, w, flush)
		})
	} else {
		err = sendSpan(w, file, size, part)
	}
	if err != nil {
		// The status is already sent; see sendOutput.
		panic(http.ErrAbortHandler)
	}
}

// sendSpan sends one part of a file as a complete response.
func sendSpan(w http.ResponseWriter, file io.ReaderAt, size int64, part span) error {
	status := http.StatusOK
	if part.ranged {
		status = http.StatusPartialContent
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", part.start, part.start+part.length-1, size))
	}
	// Tells a download tool that it can resume with a Range header.
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Length", strconv.FormatInt(part.length, 10))
	w.WriteHeader(status)
	_, err := io.Copy(w, io.NewSectionReader(file, part.start, part.length))
	return err
}

// requestedRange is one byte range of a Range header. A suffix range, which
// names the last bytes of the file, has only a length.
type requestedRange struct {
	first, last int64
	open        bool
	suffix      bool
}

// byteRange reads a Range header. It returns nil for no header and for a
// range in a unit other than bytes, which HTTP says to ignore. Several
// ranges in one request are refused: the answer would be a multipart body,
// which no client of this API needs.
func byteRange(header string) (*requestedRange, error) {
	spec, isBytes := strings.CutPrefix(header, "bytes=")
	if !isBytes {
		return nil, nil
	}
	refused := invalidRequest("Range: %q must name one range of bytes, such as bytes=100-", header)
	first, last, found := strings.Cut(strings.TrimSpace(spec), "-")
	if !found || strings.Contains(spec, ",") {
		return nil, refused
	}
	if first == "" {
		length, err := strconv.ParseInt(last, 10, 64)
		if err != nil || length < 0 {
			return nil, refused
		}
		return &requestedRange{last: length, suffix: true}, nil
	}
	requested := &requestedRange{open: last == ""}
	var err error
	if requested.first, err = strconv.ParseInt(first, 10, 64); err != nil || requested.first < 0 {
		return nil, refused
	}
	if !requested.open {
		if requested.last, err = strconv.ParseInt(last, 10, 64); err != nil || requested.last < requested.first {
			return nil, refused
		}
	}
	return requested, nil
}

// spanOf returns the part of a file of the given size that a read delivers,
// and false when the read starts past the end.
//
// With "offset", a read from exactly the end is an empty answer: that is
// what a client gets that asks whether there is more. A Range header that
// names no byte of the file cannot be satisfied, as HTTP defines it.
func spanOf(size, offset int64, requested *requestedRange) (span, bool) {
	switch {
	case requested == nil:
		return span{start: offset, length: size - offset}, offset <= size
	case requested.suffix:
		length := min(requested.last, size)
		return span{start: size - length, length: length, ranged: true}, length > 0
	case requested.first >= size:
		return span{}, false
	case requested.open:
		return span{start: requested.first, length: size - requested.first, ranged: true}, true
	}
	last := min(requested.last, size-1)
	return span{start: requested.first, length: last - requested.first + 1, ranged: true}, true
}
