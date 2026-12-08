package follow

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/bhilton/remote-agent/internal/files"
)

// limitKey is the key under which the problem of too many files is
// remembered. No path is empty.
const limitKey = ""

// look brings the set of followed files up to date with what is on disk:
// it finds the files of the cursor, notices followed files that have lost
// or changed their name, and starts to follow files that are new.
func (f *Follower) look(send func(Event) error) error {
	// Every name that matches now, with the identity of its file. A name
	// is taken out when it turns out to belong to a followed file; what is
	// left at the end are the new files.
	names := f.matching()
	if f.resume != nil {
		positions := f.resume
		f.resume = nil
		for _, p := range positions {
			if err := f.resumeFile(send, p, names); err != nil {
				return err
			}
		}
	}
	for _, file := range f.files {
		if err := f.checkName(send, file, names); err != nil {
			return err
		}
	}
	return f.discover(send, names)
}

// matching returns the regular files that match a pattern, with their
// identities.
func (f *Follower) matching() map[string]files.Identity {
	found := map[string]files.Identity{}
	candidates := f.candidates()
	// A problem is forgotten with its file, so that it is reported again
	// if the file comes back with it.
	maps.DeleteFunc(f.problems, func(path, _ string) bool {
		return path != limitKey && !slices.Contains(candidates, path)
	})
	for _, path := range candidates {
		// Only regular files are followed. Opening a pipe would block, and
		// a directory has nothing to deliver.
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if id, err := files.IdentityAt(path); err == nil {
			found[path] = id
		}
	}
	return found
}

// nameOf returns a name in names that belongs to the identity, and takes
// it out.
func nameOf(id files.Identity, names map[string]files.Identity) (string, bool) {
	for _, path := range sortedKeys(names) {
		if names[path] == id {
			delete(names, path)
			return path, true
		}
	}
	return "", false
}

// checkName finds out whether a followed file still has its name.
//
// A program rotates its log by renaming it and starting a new file under
// the old name, or by removing it. The file is held open, so it stays
// readable either way, and it is read to its end before it is given up.
func (f *Follower) checkName(send func(Event) error, file *followed, names map[string]files.Identity) error {
	if file.ending != "" {
		return nil
	}
	id, taken := names[file.path]
	if taken && id == file.id {
		delete(names, file.path)
		return nil
	}
	// Whether the file was removed is asked of the open file and before
	// anything else. On a Windows that removes a file only when its last
	// handle closes, nothing can use the name again until the agent lets
	// go of the file.
	if held, err := files.Inspect(file.file); err == nil && !held.Linked {
		file.ending = Removed
		return nil
	}
	if path, found := nameOf(file.id, names); found {
		// The new name matches as well, so this is still a file the client
		// asked for. Given up here, it would be found again as a new file
		// in the next pass and delivered a second time from its start.
		file.path = path
		return send(Event{Kind: Renamed, File: file.number, Path: path})
	}
	if taken {
		// Another file has the name.
		file.ending = Rotated
	}
	// Otherwise the file was renamed and nothing has its old name yet. Its
	// writer may still have it open and write to it, until it starts the
	// new file. So it is followed until that file appears.
	return nil
}

// discover starts to follow every file whose name is left and that is not
// followed under another name already.
func (f *Follower) discover(send func(Event) error, names map[string]files.Identity) error {
	for _, path := range sortedKeys(names) {
		if f.holds(names[path]) {
			// A second name of a file that is followed already.
			continue
		}
		if len(f.files) >= MaxFiles {
			return f.report(send, limitKey, fmt.Sprintf("%d files are followed, which is as many as one request may; the others that match are not followed", MaxFiles))
		}
		if err := f.start(send, path, 0, ""); err != nil {
			return err
		}
	}
	delete(f.problems, limitKey)
	return nil
}

// start opens the file at path and follows it from offset. A file that
// cannot be opened is reported as a problem and looked at again in the next
// pass.
func (f *Follower) start(send func(Event) error, path string, offset int64, ending string) error {
	file, err := files.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return f.report(send, path, problemText(err))
	}
	held, err := files.Inspect(file)
	if err != nil || f.holds(held.Identity) {
		_ = file.Close()
		return nil
	}
	delete(f.problems, path)
	return f.follow(send, &followed{path: path, id: held.Identity, delivery: newDelivery(file, offset), ending: ending})
}

// follow adds an open file to the followed ones and announces it.
func (f *Follower) follow(send func(Event) error, file *followed) error {
	f.number++
	file.number = f.number
	f.files = append(f.files, file)
	return send(Event{Kind: Found, File: file.number, Path: file.path, Offset: file.offset})
}

// problemText returns the reason of an error without the path, which the
// event carries by itself.
func problemText(err error) string {
	if pathError, ok := errors.AsType[*fs.PathError](err); ok {
		return pathError.Err.Error()
	}
	return err.Error()
}

// resumeFile finds the file of a cursor position and follows it from where
// the position stands, or reports that it is lost.
func (f *Follower) resumeFile(send func(Event) error, p position, names map[string]files.Identity) error {
	// The position was checked when the cursor was decoded.
	id, _ := files.ParseIdentity(p.Identity)
	if f.holds(id) || len(f.files) >= MaxFiles {
		// No cursor of a Follower names a file twice or more files than
		// one may follow.
		return nil
	}
	if resumed := openIfSame(p.Path, id, p); resumed != nil {
		delete(names, p.Path)
		return f.follow(send, &followed{path: p.Path, id: id, delivery: resumed})
	}
	// The file no longer has its name: it was rotated while no one
	// followed. Under another name that matches, it is still a file the
	// client asked for.
	for _, path := range sortedKeys(names) {
		if names[path] != id {
			continue
		}
		if resumed := openIfSame(path, id, p); resumed != nil {
			delete(names, path)
			return f.follow(send, &followed{path: path, id: id, delivery: resumed})
		}
	}
	// Rotation normally renames a log within its directory. Found there,
	// the rest of the file is delivered before it is given up.
	if resumed := findInDirectory(filepath.Dir(p.Path), id, p); resumed != nil {
		return f.follow(send, &followed{path: p.Path, id: id, delivery: resumed, ending: Rotated})
	}
	return send(Event{Kind: Lost, Path: p.Path, Offset: p.Offset})
}

// openIfSame opens the file at path when it is the file that the position
// means, and returns its delivery from the position's offset on. Otherwise
// it returns nil. The file is the one meant when it has the identity, starts
// with the bytes the cursor has a checksum of, and holds before the offset
// the bytes the cursor has a checksum of.
func openIfSame(path string, id files.Identity, p position) *delivery {
	if at, err := files.IdentityAt(path); err != nil || at != id {
		return nil
	}
	file, err := files.Open(path)
	if err != nil {
		return nil
	}
	held, err := files.Inspect(file)
	if err != nil || held.Identity != id || !startsAs(file, held.Size, p) {
		_ = file.Close()
		return nil
	}
	d, same := continues(file, p)
	if !same {
		_ = file.Close()
		return nil
	}
	return d
}

// startsAs reports whether the file starts with the bytes the position has
// a checksum of.
func startsAs(file *os.File, size int64, p position) bool {
	if p.PrefixLength == 0 || size < p.PrefixLength {
		// A file that is shorter than what was delivered was truncated.
		// It is followed, and reading it reports the truncation.
		return true
	}
	prefix, err := prefixOf(file, p.PrefixLength)
	return err == nil && prefix == p.Prefix
}

// continues returns the delivery of the file from the position's offset
// on, keeping the bytes before the offset as the file holds them now. It
// reports false when those bytes are not the ones the position has a
// checksum of, or cannot be read.
func continues(file *os.File, p position) (*delivery, bool) {
	d := newDelivery(file, p.Offset)
	err := d.takeTrail()
	if errors.Is(err, errRewritten) {
		// Shorter than the offset: truncated. It is followed, and its
		// first read reports the truncation, also when it has grown past
		// the offset by then.
		return d, true
	}
	if err != nil || (p.Tail != "" && checksum(d.kept) != p.Tail) {
		return nil, false
	}
	// A cursor without the checksum comes from an agent that did not
	// write one. The bytes the file holds now are the best there is.
	return d, true
}

// findInDirectory looks through a directory for the file of a position and
// returns its delivery, or nil.
func findInDirectory(dir string, id files.Identity, p position) *delivery {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		if resumed := openIfSame(filepath.Join(dir, entry.Name()), id, p); resumed != nil {
			return resumed
		}
	}
	return nil
}
