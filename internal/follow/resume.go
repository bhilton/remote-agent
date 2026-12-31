package follow

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/bhilton/remote-agent/internal/files"
)

// A pending position reserves its identity until the delivered bytes can
// be verified. Only the position travels in the cursor.
type pending struct {
	position
	id      files.Identity
	hint    string // Last known name outside the patterns during a rename gap.
	problem string
}

func (f *Follower) resumeFile(send func(Event) error, p *pending, names map[string]files.Identity) error {
	path, d, err := p.reopen(names)
	if d == nil && (err == nil || errors.Is(err, errRewritten)) {
		return send(Event{Kind: Lost, Path: p.Path, Offset: p.Offset})
	}
	// A matching name can appear after matching, during the directory
	// search. Keep the logical path during a gap outside the patterns.
	matching := path == p.Path || f.matches(path)
	if matching {
		names[path] = p.id
	} else {
		path = p.Path
	}
	if d != nil {
		return f.follow(send, &followed{path: path, id: p.id, delivery: d})
	}
	message := problemText(err)
	if at, taken := names[p.Path]; !matching && taken && at != p.id {
		// No matching alias remains and the file cannot be drained.
		return send(Event{Kind: Problem, Path: p.Path, Message: "dropped position after rotation; remaining bytes may be lost: " + message})
	}
	changed := message != p.problem
	p.problem = message
	// A later rename gap belongs to the last matching name. Searching
	// the old directory or draining against its replacement can lose the file.
	previousPath := p.Path
	p.Path = path
	if matching {
		p.hint = ""
	}
	f.pending = append(f.pending, *p)
	if changed {
		return send(Event{Kind: Problem, Path: previousPath, Message: message})
	}
	return nil
}

// reopen prefers the original path, then any matching alias. Check the
// original again because it may have returned since matching saw a replacement.
func (p *pending) reopen(names map[string]files.Identity) (string, *delivery, error) {
	d, err := p.openIfSame(p.Path)
	if d != nil || errors.Is(err, errRewritten) {
		return p.Path, d, err
	}
	failed := p.Path
	for _, path := range namesOf(p.id, names) {
		if path == p.Path {
			continue
		}
		alias, cause := p.openIfSame(path)
		if alias != nil || errors.Is(cause, errRewritten) {
			return path, alias, cause
		}
		if cause != nil && err == nil {
			failed, err = path, cause
		}
	}
	if err != nil {
		return failed, nil, err
	}
	// Search the directory only when the identity has disappeared from
	// the patterns and its last known location.
	d, err = p.findInDirectory()
	return p.hint, d, err
}

func (p *pending) findInDirectory() (*delivery, error) {
	if p.hint != "" {
		if d, err := p.openIfSame(p.hint); d != nil || err != nil {
			return d, err
		}
	}
	dir := filepath.Dir(p.Path)
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		if d, err := p.openIfSame(path); d != nil || err != nil {
			p.hint = path
			return d, err
		}
	}
	p.hint = ""
	return nil, nil
}

// openIfSame returns nil, nil if the identity isn't at path. Only a
// successful read can establish a mismatch with the saved checksum.
func (p *pending) openIfSame(path string) (*delivery, error) {
	if at, err := files.IdentityAt(path); err != nil || at != p.id {
		return nil, nil
	}
	file, err := files.Open(path)
	if err != nil {
		return nil, err
	}
	held, err := files.Inspect(file)
	if err != nil || held.Identity != p.id {
		_ = file.Close()
		return nil, err
	}
	d := newDelivery(file, p.Offset)
	err = d.takeTrail()
	if errors.Is(err, errRewritten) {
		// A shorter file is followed again from its start after Truncated.
		return d, nil
	}
	if err == nil && p.Offset > 0 && checksum(d.kept) != p.Tail {
		err = errRewritten
	}
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	return d, nil
}
