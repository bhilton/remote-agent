package follow

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/bhilton/remote-agent/internal/files"
)

const (
	// MaxPatterns is how many patterns one Follower takes.
	MaxPatterns = 64
	// MaxFiles is how many files one Follower follows at a time. This
	// includes positions still waiting to reopen their files.
	MaxFiles = 256
	// chunkSize is the most bytes one Data event carries.
	chunkSize = 64 << 10
	// passBudget is about how many bytes one pass delivers before it ends
	// and a cursor is sent. It bounds what a client receives twice when a
	// connection breaks in the middle of a pass.
	passBudget = 1 << 20
)

// Follower follows the files that match its patterns. It is not safe for
// use by several goroutines.
type Follower struct {
	patterns []string
	pending  []pending
	// files are the files that are followed, in the order they were found.
	files []*followed
	// number is the number of the file found last.
	number int
	// problems holds what was last reported about a path, so that the same
	// problem is reported once and not in every pass.
	problems map[string]string
	// next is the file that the next pass reads first. Passes take turns,
	// so that one file that is written without pause does not hold up the
	// others.
	next int
	// buffer is what a file is read into: the bytes before the offset that
	// each read checks, and a chunk.
	buffer []byte
}

// followed is one file that is followed.
type followed struct {
	number int
	// path is the name the file is followed under.
	path string
	id   files.Identity
	// delivery holds the open file and where delivery of it stands.
	*delivery
	// ending is Rotated or Removed once the file is to be read to its end
	// and then given up, and empty before.
	ending string
	// problem is the last read failure, forgotten once reading succeeds.
	problem string
}

// New returns a Follower for the patterns. A pattern is an absolute path in
// which the last and any other element may hold the wildcards of
// filepath.Match. With a cursor of an earlier Follower it goes on where
// that one stood. The errors are a files.InvalidError for a pattern and
// ErrCursor.
func New(patterns []string, cursor string) (*Follower, error) {
	f := &Follower{problems: map[string]string{}}
	if len(patterns) == 0 || len(patterns) > MaxPatterns {
		return nil, files.Invalid("between 1 and %d paths are needed, and %d were given", MaxPatterns, len(patterns))
	}
	for _, pattern := range patterns {
		clean, err := files.CleanPath(pattern)
		if err != nil {
			return nil, err
		}
		if _, err := filepath.Match(clean, ""); err != nil {
			return nil, files.Invalid("the pattern %q is not valid", pattern)
		}
		if !slices.Contains(f.patterns, clean) {
			f.patterns = append(f.patterns, clean)
		}
	}
	if cursor != "" {
		positions, err := decodeCursor(cursor)
		if err != nil {
			return nil, err
		}
		// A position whose name no pattern matches belongs to another
		// request. It is not followed here.
		for _, p := range positions {
			id, _ := files.ParseIdentity(p.Identity) // Checked by decodeCursor.
			if f.matches(p.Path) && !f.holds(id) {
				f.pending = append(f.pending, pending{position: p, id: id})
			}
		}
	}
	return f, nil
}

// Close gives up every file the Follower holds open.
func (f *Follower) Close() {
	for _, file := range f.files {
		_ = file.file.Close()
	}
	f.files = nil
}

// Pass looks at everything once and calls emit for each event, with a
// Cursor event last when there were any. It reports whether there were
// events, and whether it stopped with more to deliver, in which case the
// caller runs the next pass at once. An error of emit ends the pass and is
// returned.
func (f *Follower) Pass(emit func(Event) error) (progress, more bool, err error) {
	return f.pass(emit, true)
}

func (f *Follower) pass(emit func(Event) error, retry bool) (progress, more bool, err error) {
	return f.runPass(emit, retry, nil)
}

// extraPass is nil for continuous following. A one-shot run can spend
// one extra pass reading files admitted after the drain (ADR 0033).
func (f *Follower) runPass(emit func(Event) error, retry bool, extraPass *bool) (progress, more bool, err error) {
	send := func(event Event) error {
		progress = true
		return emit(event)
	}
	names := f.matching()
	renamed, skipped, err := f.look(send, retry, names)
	if err == nil && len(skipped) > 0 && extraPass == nil {
		err = f.reportLimit(send)
	}
	if err != nil {
		return progress, false, err
	}
	beforeRead := len(f.files)
	if more, err = f.read(send); err != nil {
		return progress, false, err
	}
	if len(skipped) > 0 && extraPass != nil {
		afterRead := len(f.files)
		if more || *extraPass {
			err = f.reconsider(send, skipped, names)
		} else {
			err = f.reportLimit(send)
		}
		if err != nil {
			return progress, false, err
		}
		if !more && len(f.files) > afterRead {
			*extraPass = false
			more = true
		}
	}
	// A failed drain can drop a file without a new event when its
	// read error has already been reported. Send the new position set.
	if progress || renamed || len(f.files) < beforeRead {
		err = send(Event{Kind: Cursor, Cursor: f.Cursor()})
	}
	return progress, more, err
}

// Cursor returns the text from which a later Follower goes on after
// everything this one has emitted.
func (f *Follower) Cursor() string {
	positions := make([]position, 0, len(f.pending)+len(f.files))
	for _, p := range f.pending {
		positions = append(positions, p.position)
	}
	for _, file := range f.files {
		positions = append(positions, file.position())
	}
	return encodeCursor(positions)
}

// position returns where delivery of the file stands, for a cursor.
func (file *followed) position() position {
	p := position{Path: file.path, Identity: file.id.String(), Offset: file.offset}
	if file.offset > 0 {
		p.Tail = checksum(file.kept)
	}
	return p
}

// matches reports whether a pattern matches the path.
func (f *Follower) matches(path string) bool {
	for _, pattern := range f.patterns {
		if matched, _ := filepath.Match(pattern, path); matched || pattern == path {
			return true
		}
	}
	return false
}

// candidates returns every path that matches a pattern now, sorted.
func (f *Follower) candidates() []string {
	var paths []string
	for _, pattern := range f.patterns {
		if !hasWildcard(pattern) {
			paths = append(paths, pattern)
			continue
		}
		// The pattern was checked in New, and a directory that cannot be
		// read simply matches nothing.
		matched, _ := filepath.Glob(pattern)
		paths = append(paths, matched...)
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}

func hasWildcard(pattern string) bool {
	wildcards := `*?[`
	if filepath.Separator != '\\' {
		// Where the backslash is not the separator it quotes the next
		// character of a pattern.
		wildcards += `\`
	}
	return strings.ContainsAny(pattern, wildcards)
}

// holds reports whether the identity already has a cursor position.
func (f *Follower) holds(id files.Identity) bool {
	return slices.ContainsFunc(f.files, func(file *followed) bool { return file.id == id }) ||
		slices.ContainsFunc(f.pending, func(p pending) bool { return p.id == id })
}

// report emits a Problem for the path unless the same was reported last.
func (f *Follower) report(send func(Event) error, path, message string) error {
	if f.problems[path] == message {
		return nil
	}
	f.problems[path] = message
	return send(Event{Kind: Problem, Path: path, Message: message})
}
