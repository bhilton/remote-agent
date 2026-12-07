package agentlog

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

const (
	// filePattern matches every log file, from this agent start or another.
	filePattern = "agent-*.log"
	// startTimeLayout has no characters that a file name cannot hold on
	// Windows, and sorts in time order as text.
	startTimeLayout = "20060102T150405Z"
	// Other accounts on the machine may collect the log, so the group can
	// read it. The agent does not depend on these permissions (ADR 0010).
	dirMode  = 0o750
	fileMode = 0o640
)

// fileSet is the io.Writer behind the logger. It writes to one file at a time
// and starts the next one when the size limit is reached.
type fileSet struct {
	dir          string
	start        string
	maxFileBytes int64
	maxFiles     int

	mu       sync.Mutex
	file     *os.File
	size     int64
	sequence int
}

// openFileSet creates dir if needed and starts the first file.
func openFileSet(dir string, start time.Time, maxFileBytes int64, maxFiles int) (*fileSet, error) {
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return nil, err
	}
	s := &fileSet{
		dir:          dir,
		start:        start.UTC().Format(startTimeLayout),
		maxFileBytes: maxFileBytes,
		maxFiles:     maxFiles,
	}
	if err := s.startNextFile(); err != nil {
		return nil, err
	}
	return s, nil
}

// Write appends one log line. slog passes each line in a single call, so a
// line is never split across two files.
func (s *fileSet) Write(line []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file == nil {
		return 0, os.ErrClosed
	}
	if s.size > 0 && s.size+int64(len(line)) > s.maxFileBytes {
		// If the next file cannot be started, for example because the disk
		// is full, the line still goes to the current file. Losing log
		// lines is worse than a file over its limit, and the next write
		// tries again.
		_ = s.startNextFile()
	}
	n, err := s.file.Write(line)
	s.size += int64(n)
	return n, err
}

// Close closes the current file.
func (s *fileSet) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file == nil {
		return nil
	}
	err := s.file.Close()
	s.file = nil
	return err
}

// startNextFile creates the next file in the sequence, makes it current and
// deletes the oldest files beyond the limit. On failure the current file is
// kept.
func (s *fileSet) startNextFile() error {
	file, sequence, err := s.createNext()
	if err != nil {
		return err
	}
	if s.file != nil {
		_ = s.file.Close()
	}
	s.file, s.size, s.sequence = file, 0, sequence
	s.prune()
	return nil
}

// createNext creates the first file after the current sequence number whose
// name is free.
//
// The file is created exclusively because a log file has exactly one writer.
// A name can already be taken when a second agent with the same state
// location started within the same second, as happens during an update
// (ADR 0013). That agent keeps its file and this one takes the next number.
func (s *fileSet) createNext() (*os.File, int, error) {
	for sequence := s.sequence + 1; ; sequence++ {
		name := fmt.Sprintf("agent-%s-%06d.log", s.start, sequence)
		file, err := os.OpenFile(filepath.Join(s.dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL|os.O_APPEND, fileMode)
		if err == nil {
			return file, sequence, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, 0, err
		}
	}
}

// prune deletes the oldest log files when there are more than maxFiles.
//
// Only the files beyond the limit are candidates. One that cannot be deleted
// is left for the next rotation: on Windows a file that a client is reading
// cannot be removed. A newer file is never deleted in its place.
func (s *fileSet) prune() {
	names := s.otherLogFiles()
	// The current file counts toward the limit but is not in names.
	excess := len(names) + 1 - s.maxFiles
	for i := 0; i < excess && i < len(names); i++ {
		_ = os.Remove(filepath.Join(s.dir, names[i]))
	}
}

// otherLogFiles returns the names of the log files in the directory, oldest
// first, without the current file.
//
// File names sort by start time, and the clock of a system under test can
// jump backwards. The current file may then sort among the oldest, and it
// must never be deleted, so it is left out here.
func (s *fileSet) otherLogFiles() []string {
	// ReadDir, not filepath.Glob: Glob would read special characters in the
	// directory's own path as part of the pattern.
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil
	}
	current := filepath.Base(s.file.Name())
	var names []string
	for _, entry := range entries {
		name := entry.Name()
		if matched, _ := filepath.Match(filePattern, name); matched && name != current {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}
