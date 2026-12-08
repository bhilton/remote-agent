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
	// MaxFiles is how many files one Follower follows at a time. Each one
	// is an open file and a part of every cursor.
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
	// resume holds the positions of the cursor until the first pass has
	// looked for their files.
	resume []position
	// files are the files that are followed, in the order they were found.
	files []*followed
	// parked are files that could not be read. They are not followed, but
	// their positions stay in the cursor, so that a later request tries
	// them again from where they stand.
	parked []parkedFile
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
	// prefix is the checksum of the first prefixed bytes, kept so that it
	// is computed once and not for every cursor.
	prefix   string
	prefixed int64
}

type parkedFile struct {
	position position
	id       files.Identity
}

// New returns a Follower for the patterns. A pattern is an absolute path in
// which the last and any other element may hold the wildcards of
// filepath.Match. With a cursor of an earlier Follower it goes on where
// that one stood. The errors are a files.InvalidError for a pattern and
// ErrCursor.
func New(patterns []string, cursor string) (*Follower, error) {
	f := &Follower{problems: map[string]string{}, buffer: make([]byte, chunkSize+trailLength)}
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
		f.resume = slices.DeleteFunc(positions, func(p position) bool { return !f.matches(p.Path) })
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
	send := func(event Event) error {
		progress = true
		return emit(event)
	}
	if err := f.look(send); err != nil {
		return progress, false, err
	}
	if more, err = f.read(send); err != nil {
		return progress, false, err
	}
	if progress {
		err = emit(Event{Kind: Cursor, Cursor: f.Cursor()})
	}
	return progress, more, err
}

// Cursor returns the text from which a later Follower goes on after
// everything this one has emitted.
func (f *Follower) Cursor() string {
	positions := make([]position, 0, len(f.resume)+len(f.files)+len(f.parked))
	// Before the first pass the Follower stands where its own cursor
	// stood.
	positions = append(positions, f.resume...)
	for _, file := range f.files {
		positions = append(positions, file.position())
	}
	for _, parked := range f.parked {
		positions = append(positions, parked.position)
	}
	return encodeCursor(positions)
}

// position returns where delivery of the file stands, for a cursor.
func (file *followed) position() position {
	p := position{Path: file.path, Identity: file.id.String(), Offset: file.offset}
	if file.trailComplete() {
		p.Tail = checksum(file.kept)
	}
	length := min(file.offset, prefixLength)
	if length == 0 {
		return p
	}
	if file.prefixed != length {
		prefix, err := prefixOf(file.file, length)
		if err != nil {
			// Without a checksum of its start the file is told by its
			// identity and its last delivered bytes when the cursor is
			// used.
			return p
		}
		file.prefix, file.prefixed = prefix, length
	}
	p.PrefixLength, p.Prefix = file.prefixed, file.prefix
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

// holds reports whether a followed or parked file has the identity.
func (f *Follower) holds(id files.Identity) bool {
	if slices.ContainsFunc(f.parked, func(parked parkedFile) bool { return parked.id == id }) {
		return true
	}
	return slices.ContainsFunc(f.files, func(file *followed) bool { return file.id == id })
}

// report emits a Problem for the path unless the same was reported last.
func (f *Follower) report(send func(Event) error, path, message string) error {
	if f.problems[path] == message {
		return nil
	}
	f.problems[path] = message
	return send(Event{Kind: Problem, Path: path, Message: message})
}
