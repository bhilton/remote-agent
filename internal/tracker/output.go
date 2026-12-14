package tracker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/bhilton/remote-agent/internal/process"
)

// Streams of a process.
const (
	// Stdout names the captured standard output.
	Stdout = "stdout"
	// Stderr names the captured standard error.
	Stderr = "stderr"
)

// followPollInterval is how often a followed output file is looked at for
// new bytes. Following is polling on purpose, here and for other files
// (ADR 0033): it costs only while a client follows.
const followPollInterval = 100 * time.Millisecond

// ErrNotCaptured means the stream of the process is not recorded in a file
// of its own: it is discarded, or stderr goes to the file of stdout.
var ErrNotCaptured = errors.New("the stream is not captured in a file of its own")

// Output is one captured stream of a process. The process writes the file
// itself (ADR 0005); an Output only reads it.
type Output struct {
	tracker *Tracker
	id      string
	dir     process.Dir
	path    string
}

// Output returns the captured stream of the process. The errors are
// process.ErrNotFound and ErrNotCaptured.
func (t *Tracker) Output(id, stream string) (*Output, error) {
	p, err := t.current(id)
	if err != nil {
		return nil, err
	}
	captured := p.Stdout
	if stream == Stderr {
		captured = p.Stderr
	}
	if captured == nil {
		return nil, ErrNotCaptured
	}
	return &Output{tracker: t, id: id, dir: t.store.Dir(id), path: captured.Path}, nil
}

// Size returns the number of bytes captured so far. It is zero while the
// runner has not created the file yet.
func (o *Output) Size() (int64, error) {
	info, err := os.Stat(o.path)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

// Copy writes length bytes of the stream to w, starting at offset. The
// caller has checked both against Size.
func (o *Output) Copy(w io.Writer, offset, length int64) error {
	if length == 0 {
		return nil
	}
	file, err := os.Open(o.path)
	if err != nil {
		return err
	}
	defer file.Close()
	_, err = io.Copy(w, io.NewSectionReader(file, offset, length))
	return err
}

// Follow writes the stream to w from offset on and keeps writing as bytes
// are appended. It calls flush after writing and idle, when supplied,
// after an empty poll while the process still runs. It returns
// nil once the process has finished and everything was written, and an error
// when it had to stop before that, for example because ctx is done.
func (o *Output) Follow(ctx context.Context, w io.Writer, offset int64, flush func(), idle func() error) error {
	var file *os.File
	defer func() {
		if file != nil {
			_ = file.Close()
		}
	}()
	poll := time.NewTicker(followPollInterval)
	defer poll.Stop()
	for {
		changed, _ := o.tracker.changes.next(o.id)
		// Whether the process has finished is found out before the file is
		// read. Found out after, bytes written between the read and the end
		// of the process would be left out.
		//
		// The tracker is asked, not the records alone: the runner of a
		// process that an earlier agent started can be lost, and the
		// records then never say that the process is over. The tracker
		// notices and gives the process its outcome (ADR 0029).
		finished, err := o.tracker.finished(o.id, o.dir)
		if err != nil {
			return err
		}
		if file == nil {
			if file, err = o.openAt(offset); err != nil {
				return err
			}
		}
		var written int64
		if file != nil {
			written, err = io.Copy(w, file)
			if err != nil {
				return err
			}
			if written > 0 {
				flush()
			}
		}
		if finished {
			return nil
		}
		if written == 0 && idle != nil {
			if err := idle(); err != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		case <-poll.C:
		}
	}
}

// openAt opens the file positioned at offset. It returns nil while the
// runner has not created the file yet.
func (o *Output) openAt(offset int64) (*os.File, error) {
	file, err := os.Open(o.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("%s: %w", o.path, err)
	}
	return file, nil
}

// ReadPrefix returns up to limit bytes and the size of the captured stream
// at the time of the read. A stream whose file has yet to appear is empty.
// A process withdrawn before the open returns process.ErrNotFound.
func ReadPrefix(output *process.Output, limit int64) ([]byte, int64, error) {
	file, err := os.Open(output.Path)
	if errors.Is(err, fs.ErrNotExist) {
		// Withdrawal renames the process directory between lookup and open.
		// Only a capture with no known bytes in a directory that still
		// exists can be waiting for the runner to create it.
		_, dirErr := os.Stat(filepath.Dir(output.Path))
		if errors.Is(dirErr, fs.ErrNotExist) {
			return nil, 0, process.ErrNotFound
		}
		if dirErr != nil {
			return nil, 0, dirErr
		}
		if output.Size == 0 {
			return []byte{}, 0, nil
		}
	}
	if err != nil {
		return nil, 0, err
	}
	defer file.Close()
	// Process metadata treats stat failures as zero. For an explicit read
	// check the open file and bound the read by that same snapshot, since a
	// command may append more data while we read.
	info, err := file.Stat()
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() {
		return nil, 0, fmt.Errorf("%s: not a regular file", output.Path)
	}
	size := info.Size()
	data := make([]byte, min(size, limit))
	if _, err := io.ReadFull(file, data); err != nil {
		return nil, 0, fmt.Errorf("reading %s: %w", output.Path, err)
	}
	return data, size, nil
}
