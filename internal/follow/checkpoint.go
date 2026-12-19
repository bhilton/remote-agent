package follow

import (
	"errors"
	"io/fs"
	"os"

	"github.com/bhilton/remote-agent/internal/files"
)

// checkpoint observes each file once. Unlike a live pass it has no next
// look to recover from a failed observation, so report incomplete results.
func (f *Follower) checkpoint(send func(Event) error) error {
	for _, path := range f.candidates() {
		file, held, err := openCandidate(path)
		if err != nil {
			if err := f.report(send, path, problemText(err)); err != nil {
				return err
			}
			continue
		}
		if file == nil {
			continue
		}
		if f.holds(held.Identity) {
			_ = file.Close()
			continue
		}
		if len(f.files) >= MaxFiles {
			_ = file.Close()
			return f.reportLimit(send)
		}
		if err := f.checkpointFile(send, file, held); err != nil {
			return err
		}
	}
	return nil
}

// openCandidate ignores missing names and nonregular files. Checking
// before opening avoids blocking on a pipe.
func openCandidate(path string) (*os.File, files.Held, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, files.Held{}, nil
	}
	if err != nil {
		return nil, files.Held{}, err
	}
	if !info.Mode().IsRegular() {
		return nil, files.Held{}, nil
	}
	file, err := files.Open(path)
	if err != nil {
		return nil, files.Held{}, err
	}
	// Rotation can change what the name refers to after Stat. Take
	// identity, offset and trailing bytes from the same handle.
	held, err := files.Inspect(file)
	if err != nil {
		_ = file.Close()
		return nil, files.Held{}, err
	}
	return file, held, nil
}

func (f *Follower) checkpointFile(send func(Event) error, file *os.File, held files.Held) error {
	d := newDelivery(file, held.Size)
	if err := d.takeTrail(); err != nil {
		_ = file.Close()
		return f.report(send, file.Name(), problemText(err))
	}
	return f.follow(send, &followed{path: file.Name(), id: held.Identity, delivery: d})
}
