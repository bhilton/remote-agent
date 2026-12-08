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
// that its name stands for, or no longer continues what was delivered: it
// has become shorter, or was emptied and written again. Going on would not
// deliver what the name holds.
var ErrNoLongerThere = errors.New("the file was truncated, rewritten, renamed, replaced or removed")

// Tail writes an open file to w from offset on and keeps writing as bytes
// are appended, looking at the file at the given interval. It calls flush
// whenever it has written something. The client has the bytes before
// offset already, so they are what the file must hold there.
//
// Tail never ends by itself while the file stays what it is: a file has no
// end that anyone could know of. It returns the error of ctx when ctx is
// done, and ErrNoLongerThere when path no longer names the file, after it
// has written what the file still held. It returns ErrNoLongerThere as
// well, without writing anything of the new content, when the file no
// longer holds what was delivered before the offset: it was truncated, or
// emptied and written again, also past the offset. A client that has to
// get past a rotation follows with a Follower.
func Tail(ctx context.Context, file *os.File, path string, offset int64, interval time.Duration, w io.Writer, flush func()) error {
	d := newDelivery(file, offset)
	if err := d.takeTrail(); err != nil {
		return noLongerThere(err)
	}
	buffer := make([]byte, chunkSize+trailLength)
	for {
		gone := !names(path, file)
		// The name is looked at before the file is read: what is appended
		// between the two is then still delivered before Tail gives up.
		held, err := files.Inspect(file)
		if err != nil {
			return err
		}
		if held.Size < d.offset {
			return ErrNoLongerThere
		}
		written, err := writeUpTo(d, buffer, held.Size, w)
		if written > 0 {
			flush()
		}
		if err != nil {
			return noLongerThere(err)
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

// writeUpTo writes what the file holds from the delivery's offset to size,
// or to its end when that comes first, and returns how many bytes it
// wrote.
func writeUpTo(d *delivery, buffer []byte, size int64, w io.Writer) (written int64, err error) {
	for d.offset < size {
		data, readErr := d.next(buffer)
		if len(data) > 0 {
			count, writeErr := w.Write(data)
			written += int64(count)
			if writeErr == nil && count < len(data) {
				writeErr = io.ErrShortWrite
			}
			if writeErr != nil {
				return written, writeErr
			}
		}
		if errors.Is(readErr, io.EOF) {
			return written, nil
		}
		if readErr != nil {
			return written, readErr
		}
	}
	return written, nil
}

// noLongerThere returns ErrNoLongerThere for a file that no longer
// continues what was delivered, and other errors as they are.
func noLongerThere(err error) error {
	if errors.Is(err, errRewritten) {
		return ErrNoLongerThere
	}
	return err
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
