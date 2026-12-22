package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"unicode/utf8"

	"github.com/bhilton/remote-agent/internal/process"
	"github.com/bhilton/remote-agent/internal/tracker"
)

const (
	maxPageBytes    = 16 << 20
	maxProcessBytes = 50 << 20
	maxDetailBytes  = 64 << 10
)

// A launch error can repeat a very long program name. Keep the explanation
// at the end and the context at the start, leaving the disk record intact.
func responseDetail(detail string) string {
	if len(detail) <= maxDetailBytes {
		return detail
	}
	const marker = " ... [middle omitted] ... "
	const keep = (maxDetailBytes - len(marker)) / 2
	left, right := keep, len(detail)-keep
	for !utf8.RuneStart(detail[left]) {
		left--
	}
	for !utf8.RuneStart(detail[right]) {
		right++
	}
	return detail[:left] + marker + detail[right:]
}

// HTML escaping can expand a single byte to six. Process responses are
// plain JSON and their byte budget relies on this encoding (ADR 0039).
func encodeProcess(dst *bytes.Buffer, body processBody) error {
	enc := json.NewEncoder(dst)
	enc.SetEscapeHTML(false)
	return enc.Encode(body)
}

func (a *api) writeProcessPage(w http.ResponseWriter, filter tracker.Filter, after string, limit, budget int) {
	const start = `{"processes":[`
	var data bytes.Buffer
	data.WriteString(start)
	next, err := a.processes.List(filter, after, limit, func(p *process.Process, position string) (bool, error) {
		before := data.Len()
		first := before == len(start)
		if !first {
			if before >= budget {
				return false, nil
			}
			data.WriteByte(',')
		}
		if err := encodeProcess(&data, a.processBodyOf(p)); err != nil {
			return false, err
		}
		data.Truncate(data.Len() - 1) // Only the completed page has a trailing newline.
		// Always accept the first match so even a large process advances the walk.
		if !first && data.Len()+len(pageEnd(position)) > budget {
			data.Truncate(before)
			return false, nil
		}
		return true, nil
	})
	if err != nil {
		a.fail(w, err)
		return
	}
	data.WriteString(pageEnd(next))
	a.sendProcessJSON(w, http.StatusOK, data.Bytes())
}

// The tracker supplies only validated, fixed-width directory IDs. A later
// filtered directory can change the continuation without changing its size.
func pageEnd(next string) string {
	if next == "" {
		return "]}\n"
	}
	return `],"next":"` + next + "\"}\n"
}

func (a *api) sendProcessJSON(w http.ResponseWriter, status int, data []byte) {
	if len(data) > maxProcessBytes {
		a.fail(w, fmt.Errorf("encoded process response exceeds %d MiB", maxProcessBytes>>20))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}
