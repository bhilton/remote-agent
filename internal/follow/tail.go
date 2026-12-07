package follow

import (
	"context"
	"errors"
	"io"
	"os"
	"time"

	"github.com/bhilton/remote-agent/internal/files"
)

// ErrNoLongerThere means a file that Tail followed is no longer the file
// that its name stands for, or has become shorter, so that going on would
// not deliver what the name holds.
var ErrNoLongerThere = errors.New("the file was truncated, renamed, replaced or removed")

// Tail writes an open file to w from offset on and keeps writing as bytes
// are appended, looking at the file at the given interval. It calls flush
// whenever it has written something.
//
// Tail never ends by itself while the file stays what it is: a file has no
// end that anyone could know of. It returns the error of ctx when ctx is
// done, and ErrNoLongerThere when the file was truncated or path no longer
// names it, after it has written what the file still held. A client that
// has to get past a rotation follows with a Follower.
func Tail(ctx context.Context, file *os.File, path string, offset int64, interval time.Duration, w io.Writer, flush func()) error {
	for {
		gone := !names(path, file)
		// The name is looked at before the file is read: what is appended
		// between the two is then still delivered before Tail gives up.
		held, err := files.Inspect(file)
		if err != nil {
			return err
		}
		if held.Size < offset {
			return ErrNoLongerThere
		}
		written, err := io.Copy(w, io.NewSectionReader(file, offset, held.Size-offset))
		offset += written
		if err != nil {
			return err
		}
		if written > 0 {
			flush()
		}
		if gone {
			return ErrNoLongerThere
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
	}
}

// names reports whether path is a name of the open file.
func names(path string, file *os.File) bool {
	held, err := files.Inspect(file)
	if err != nil || !held.Linked {
		return false
	}
	id, err := files.IdentityAt(path)
	return err == nil && id == held.Identity
}
