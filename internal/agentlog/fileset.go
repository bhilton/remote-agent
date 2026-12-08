package agentlog

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// A log file is named agent-<start time>-<sequence>.log.
	filePrefix = "agent-"
	fileSuffix = ".log"
	// startTimeLayout has no characters that a file name cannot hold on
	// Windows.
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

// createNext creates the file with the next sequence number.
//
// The number continues from the highest one in the directory, whichever
// agent start wrote that file. The sequence is the only order of the files
// that does not come from the clock, and pruning depends on it (logFiles).
func (s *fileSet) createNext() (*os.File, int, error) {
	highest := s.sequence
	if files := s.logFiles(); len(files) > 0 {
		highest = max(highest, files[len(files)-1].sequence)
	}
	return s.createAfter(highest)
}

// createAfter creates the first file after the given sequence number whose
// name is free.
//
// The file is created exclusively because a log file has exactly one writer.
// A name can already be taken when a second agent with the same state
// location started within the same second and found the same highest
// number, as can happen during an update (ADR 0013). That agent keeps its
// file and this one takes the next number.
func (s *fileSet) createAfter(sequence int) (*os.File, int, error) {
	for sequence++; ; sequence++ {
		name := fmt.Sprintf("%s%s-%06d%s", filePrefix, s.start, sequence, fileSuffix)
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
	current := filepath.Base(s.file.Name())
	others := slices.DeleteFunc(s.logFiles(), func(file logFile) bool { return file.name == current })
	excess := len(others) + 1 - s.maxFiles
	for i := 0; i < excess && i < len(others); i++ {
		_ = os.Remove(filepath.Join(s.dir, others[i].name))
	}
}

// logFile is a log file in the directory, from this agent start or another.
type logFile struct {
	name     string
	sequence int
}

// logFiles returns the log files in the directory, oldest first.
//
// The order is that of the sequence numbers and never that of the start
// times in the names, nor of modification times. Those come from the clock,
// and the clock of a system under test can be set back (ADR 0023). By name,
// a run that started after that deleted the files it had just written and
// kept the ones from before for good, and at every later start the log of
// the run before was deleted while a file named under the later clock
// stayed.
//
// Two files can have the same number: agents that ran at the same time can
// each take it, and a version of the agent that began every start at 1
// wrote nothing else. Such files are ordered by name, which is the best
// that is known about them.
func (s *fileSet) logFiles() []logFile {
	// ReadDir, not filepath.Glob: Glob would read special characters in the
	// directory's own path as part of the pattern.
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil
	}
	var files []logFile
	for _, entry := range entries {
		if sequence, ok := sequenceOf(entry.Name()); ok {
			files = append(files, logFile{name: entry.Name(), sequence: sequence})
		}
	}
	slices.SortFunc(files, func(a, b logFile) int {
		return cmp.Or(cmp.Compare(a.sequence, b.sequence), cmp.Compare(a.name, b.name))
	})
	return files
}

// sequenceOf returns the sequence number in the name of a log file. It
// reports false for a name that is not a log file's: the agent deletes only
// files whose place in the order it knows.
func sequenceOf(name string) (int, bool) {
	middle, found := strings.CutPrefix(name, filePrefix)
	if !found {
		return 0, false
	}
	if middle, found = strings.CutSuffix(middle, fileSuffix); !found {
		return 0, false
	}
	digits := middle[strings.LastIndexByte(middle, '-')+1:]
	// Atoi alone would accept a sign.
	if digits == "" || strings.Trim(digits, "0123456789") != "" {
		return 0, false
	}
	sequence, err := strconv.Atoi(digits)
	return sequence, err == nil
}
