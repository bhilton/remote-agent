package agentlog

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
)

const (
	maxFileBytes = 10 << 20
	maxFiles     = 10

	// Other accounts on the machine may collect the log, so the group can
	// read it. The agent does not depend on these permissions (ADR 0010).
	dirMode  = 0o750
	fileMode = 0o640
)

// fileSet is the io.Writer behind the logger. It writes to one file at a time
// and starts the next one when the size limit is reached.
type fileSet struct {
	dir      string
	mu       sync.Mutex
	file     *os.File
	size     int64
	sequence int
}

// openFileSet creates dir if needed and starts the first file.
func openFileSet(dir string) (*fileSet, error) {
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return nil, err
	}
	s := &fileSet{dir: dir}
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
	if s.size > 0 && s.size+int64(len(line)) > maxFileBytes {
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

// createNext creates the file with the next sequence number.
//
// The number continues from the highest one in the directory, whichever
// agent start wrote that file. The sequence is the only order of the files
// that does not come from the clock, and pruning depends on it (logFiles).
func (s *fileSet) createNext() (*os.File, int, error) {
	highest := s.sequence
	if files := s.logFiles(); len(files) > 0 {
		highest = max(highest, files[len(files)-1])
	}
	return s.createAfter(highest)
}

// createAfter creates the first file after the given sequence number whose
// name is free.
//
// The file is created exclusively because a log file has exactly one writer.
// During an update two agents can choose the same number (ADR 0013).
// The second writer takes the next free name.
func (s *fileSet) createAfter(sequence int) (*os.File, int, error) {
	for sequence++; ; sequence++ {
		name := fileName(sequence)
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
	// The current file counts toward the limit and is never a candidate.
	// It has the highest number when it is created, but a second agent in
	// the same directory can pass it.
	others := slices.DeleteFunc(s.logFiles(), func(n int) bool { return n == s.sequence })
	for i := 0; i < len(others)+1-maxFiles; i++ {
		_ = os.Remove(filepath.Join(s.dir, fileName(others[i])))
	}
}

// logFiles returns the log sequence numbers in the directory, oldest first.
//
// Compare numbers because text order breaks at seven digits and the
// machine clock can move backwards (ADR 0023).
func (s *fileSet) logFiles() []int {
	// ReadDir, not filepath.Glob: Glob would read special characters in the
	// directory's own path as part of the pattern.
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil
	}
	var files []int
	for _, entry := range entries {
		if sequence, ok := sequenceOf(entry.Name()); ok {
			files = append(files, sequence)
		}
	}
	slices.Sort(files)
	return files
}

func fileName(sequence int) string {
	return fmt.Sprintf("agent-%06d.log", sequence)
}

// Only count names the agent itself produces. Accepting extra prefixes,
// signs or padding would make unrelated files eligible for deletion.
func sequenceOf(name string) (int, bool) {
	digits := strings.TrimSuffix(strings.TrimPrefix(name, "agent-"), ".log")
	sequence, err := strconv.Atoi(digits)
	return sequence, err == nil && sequence > 0 && name == fileName(sequence)
}
