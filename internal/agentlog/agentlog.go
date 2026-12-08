// Package agentlog writes the agent's own log (ADR 0020).
//
// The log is JSON lines produced with log/slog. Every line has "time"
// (RFC 3339, UTC), "level" and "msg". Lines go to files in the log directory
// of the state location. A new file is started at every agent start and when
// the current file reaches the size limit; files are never renamed. Each
// file's name ends in a sequence number that continues across agent starts,
// and that number, not the clock, says which files are the oldest.
package agentlog

import (
	"fmt"
	"io"
	"log/slog"
	"time"
)

// Options configure Open.
type Options struct {
	// Dir is the directory the files are written to. It is created if needed.
	Dir string
	// Start is the agent's start time. It is part of every file name, and
	// nothing depends on it being right.
	Start time.Time
	// Level is the lowest level that is written.
	Level slog.Level
	// MaxFileBytes is the size at which a new file is started.
	MaxFileBytes int64
	// MaxFiles is the number of log files kept in Dir. The ones with the
	// lowest sequence numbers are deleted.
	MaxFiles int
	// Stderr, when not nil, receives a copy of every line. It is set in
	// developer mode.
	Stderr io.Writer
}

// Log is an open agent log.
type Log struct {
	// Logger writes to the log.
	Logger *slog.Logger
	files  *fileSet
}

// Open starts a new log file in opts.Dir and returns a logger that writes to
// it.
func Open(opts Options) (*Log, error) {
	files, err := openFileSet(opts.Dir, opts.Start, opts.MaxFileBytes, opts.MaxFiles)
	if err != nil {
		return nil, fmt.Errorf("agent log: %w", err)
	}
	var out io.Writer = files
	if opts.Stderr != nil {
		// The file comes first: MultiWriter stops at the first failure, and
		// a closed stderr must not cost the line in the file.
		out = io.MultiWriter(files, opts.Stderr)
	}
	handler := slog.NewJSONHandler(out, &slog.HandlerOptions{
		Level:       opts.Level,
		ReplaceAttr: utcTime,
	})
	return &Log{Logger: slog.New(handler), files: files}, nil
}

// Close closes the current log file.
func (l *Log) Close() error {
	return l.files.Close()
}

// utcTime rewrites the record's own time in UTC. slog writes local time, and
// the documented format is UTC so that lines from machines in different time
// zones, or with no time zone set, compare directly.
func utcTime(groups []string, a slog.Attr) slog.Attr {
	if len(groups) == 0 && a.Key == slog.TimeKey && a.Value.Kind() == slog.KindTime {
		a.Value = slog.TimeValue(a.Value.Time().UTC())
	}
	return a
}
