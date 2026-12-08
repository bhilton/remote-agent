package follow

import (
	"bytes"
	"errors"
	"io"
	"os"
)

// trailLength is how many of the last delivered bytes of a file are kept,
// to check at every read that the file still holds them.
const trailLength = 256

// errRewritten means a file no longer holds, just before the place where
// delivery stands, the bytes that were delivered there: it was emptied, and
// may have been written again past that place.
var errRewritten = errors.New("the file no longer continues what was delivered")

// delivery reads a followed file onward from the place where delivery
// stands, and checks at every read that the file still continues what was
// delivered.
//
// The size of a file does not show that it was emptied and written again
// between two looks when the new content is at least as long as what was
// delivered. Nor does its start: many logs begin with the same banner each
// time they are written. What does show it is the content just before the
// offset, so delivery keeps the last bytes it delivered and compares them
// at every read.
type delivery struct {
	file *os.File
	// offset is the number of bytes delivered.
	offset int64
	// kept holds the bytes [offset-len(kept), offset): the last ones
	// delivered, at most trailLength. They are taken from what was
	// delivered and never read back from the file later: a later read
	// could find rewritten content there and take it for what was
	// delivered.
	kept []byte
	// rewritten is set when the file was found shorter than the offset
	// before any read, so that nothing could be kept to compare. next then
	// reports errRewritten until the delivery is reset. Without it, a file
	// that grows past the offset again before the next read would be read
	// from the offset on with nothing to show that its content is new.
	rewritten bool
}

// newDelivery returns a delivery of the file from offset on that keeps no
// bytes yet.
func newDelivery(file *os.File, offset int64) *delivery {
	return &delivery{file: file, offset: offset, kept: make([]byte, 0, trailLength)}
}

// takeTrail keeps the bytes before the offset as the file holds them now,
// for a delivery that starts where someone else's delivery left off. It
// returns errRewritten when the file is shorter than the offset, and next
// reports the same from then on. It keeps nothing then or on another
// error.
func (d *delivery) takeTrail() error {
	length := min(d.offset, trailLength)
	trail := d.kept[:length]
	d.kept = d.kept[:0]
	count, err := d.file.ReadAt(trail, d.offset-length)
	if int64(count) == length {
		d.kept = trail
		return nil
	}
	if errors.Is(err, io.EOF) {
		d.rewritten = true
		return errRewritten
	}
	return err
}

// next reads the next piece of the file into buffer and returns it. The
// buffer is split: up to trailLength bytes of it hold the kept bytes as the
// file has them now, and the rest the new bytes, so a piece has at most
// len(buffer)-trailLength bytes. The buffer must be longer than
// trailLength.
//
// The error is io.EOF at the end of the file, possibly with a piece;
// errRewritten, without a piece, when the file no longer holds the kept
// bytes; or the error of the read, possibly with a piece.
func (d *delivery) next(buffer []byte) ([]byte, error) {
	if d.rewritten {
		return nil, errRewritten
	}
	keptLength := len(d.kept)
	// The check and the new bytes come from one read. With a read of its
	// own for the check, the file could be emptied and written again past
	// the offset between the two reads, and the new bytes would be taken
	// for the continuation of what was delivered.
	window := buffer[:keptLength+len(buffer)-trailLength]
	count, err := d.file.ReadAt(window, d.offset-int64(keptLength))
	if count < keptLength {
		if err == nil || errors.Is(err, io.EOF) {
			// The file ends before the offset.
			return nil, errRewritten
		}
		return nil, err
	}
	if !bytes.Equal(window[:keptLength], d.kept) {
		return nil, errRewritten
	}
	d.offset += int64(count - keptLength)
	d.kept = append(d.kept[:0], window[max(0, count-trailLength):count]...)
	return window[keptLength:count], err
}

// reset makes the delivery start over at offset zero.
func (d *delivery) reset() {
	d.offset = 0
	d.kept = d.kept[:0]
	d.rewritten = false
}

// trailComplete reports whether the delivery keeps all the bytes before the
// offset that a cursor has a checksum of: as many as were delivered and at
// most trailLength. A delivery that started at an offset without taking
// the bytes before it keeps fewer until it has delivered enough.
func (d *delivery) trailComplete() bool {
	return len(d.kept) > 0 && int64(len(d.kept)) == min(d.offset, trailLength)
}
