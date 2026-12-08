package follow

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/bhilton/remote-agent/internal/files"
)

// openDelivery opens a file of the directory and returns its delivery from
// offset on, which keeps nothing yet.
func (d *logDir) openDelivery(name string, offset int64) *delivery {
	d.t.Helper()
	file, err := files.Open(d.path(name))
	if err != nil {
		d.t.Fatal(err)
	}
	d.t.Cleanup(func() { _ = file.Close() })
	return newDelivery(file, offset)
}

// readAll reads the delivery to the end of its file and returns what it
// delivered, or the first error that is not the end of the file.
func readAll(t *testing.T, d *delivery, buffer []byte) (string, error) {
	t.Helper()
	var got strings.Builder
	for {
		data, err := d.next(buffer)
		if len(data) > len(buffer)-trailLength {
			t.Fatalf("a piece has %d bytes, want at most %d", len(data), len(buffer)-trailLength)
		}
		got.Write(data)
		if errors.Is(err, io.EOF) {
			return got.String(), nil
		}
		if err != nil {
			return got.String(), err
		}
	}
}

// The kept bytes are the last ones delivered, whatever the pieces were,
// so that appending is never taken for a rewrite, and the place where they
// are compared moves with the offset.
func TestDeliveryKeepsTheLastDeliveredBytes(t *testing.T) {
	d := newLogDir(t)
	content := strings.Repeat("0123456789", 100)
	d.write("app.log", "")
	delivery := d.openDelivery("app.log", 0)
	// A small buffer makes pieces shorter than the kept bytes.
	buffer := make([]byte, trailLength+7)
	delivered := 0
	for end := 5; end <= len(content); end += 95 {
		d.append("app.log", content[delivered:end])
		got, err := readAll(t, delivery, buffer)
		if err != nil || got != content[delivered:end] {
			t.Fatalf("at %d bytes: delivered %q, %v", end, got, err)
		}
		if delivery.offset != int64(end) || string(delivery.kept) != content[max(0, end-trailLength):end] {
			t.Fatalf("at %d bytes: offset %d keeps %q", end, delivery.offset, delivery.kept)
		}
		delivered = end
	}
}

// A change in the kept bytes alone, with the size and everything after
// the offset as before, is a rewrite. So is a file that ends inside the
// kept bytes, which is shorter than the offset.
func TestDeliveryNoticesAChangeBeforeTheOffset(t *testing.T) {
	cases := map[string]string{
		"the last delivered byte": "one\ntwoX",
		"the first kept byte":     "Xne\ntwo\n",
		"ends inside the kept":    "one\n",
		"emptied":                 "",
	}
	for name, rewritten := range cases {
		t.Run(name, func(t *testing.T) {
			d := newLogDir(t)
			d.write("app.log", "one\ntwo\n")
			delivery := d.openDelivery("app.log", 0)
			buffer := make([]byte, chunkSize+trailLength)
			if got, err := readAll(t, delivery, buffer); err != nil || got != "one\ntwo\n" {
				t.Fatalf("delivered %q, %v", got, err)
			}
			d.write("app.log", rewritten+"more\n")
			if strings.HasPrefix(rewritten+"more\n", "one\ntwo\n") {
				t.Fatal("the case does not rewrite the delivered bytes")
			}
			data, err := delivery.next(buffer)
			if !errors.Is(err, errRewritten) || len(data) != 0 {
				t.Fatalf("next returned %q, %v, want errRewritten and no data", data, err)
			}
			if delivery.offset != 8 {
				t.Errorf("the offset moved to %d on a rewrite", delivery.offset)
			}

			delivery.reset()
			if got, err := readAll(t, delivery, buffer); err != nil || got != rewritten+"more\n" {
				t.Errorf("after a reset delivered %q, %v, want the new content from its start", got, err)
			}
		})
	}
}

// A delivery that starts where another left off takes the bytes before
// its offset from the file as it is, and then checks them as its own.
func TestDeliveryTakesTheTrailOfAnOffset(t *testing.T) {
	d := newLogDir(t)
	long := strings.Repeat("x", trailLength+10)
	d.write("app.log", long+"rest\n")
	delivery := d.openDelivery("app.log", int64(len(long)))
	if err := delivery.takeTrail(); err != nil {
		t.Fatal(err)
	}
	if !delivery.trailComplete() || string(delivery.kept) != long[10:] {
		t.Fatalf("took %d bytes, want the %d before the offset", len(delivery.kept), trailLength)
	}
	buffer := make([]byte, chunkSize+trailLength)
	if got, err := readAll(t, delivery, buffer); err != nil || got != "rest\n" {
		t.Fatalf("delivered %q, %v", got, err)
	}

	short := d.openDelivery("app.log", int64(len(long))+100)
	if err := short.takeTrail(); !errors.Is(err, errRewritten) {
		t.Errorf("taking the trail past the end returned %v, want errRewritten", err)
	}
	if len(short.kept) != 0 || short.trailComplete() {
		t.Errorf("a file shorter than the offset left %d bytes kept", len(short.kept))
	}
	// The file grows past the offset before it is read. Nothing was kept
	// to compare, and the bytes at the offset are still not a continuation
	// of what someone had up to there.
	d.append("app.log", strings.Repeat("y", 200))
	if data, err := short.next(buffer); !errors.Is(err, errRewritten) || len(data) != 0 {
		t.Errorf("next returned %d bytes and %v, want errRewritten for a file that was shorter than the offset", len(data), err)
	}
	short.reset()
	if got, err := readAll(t, short, buffer); err != nil || len(got) != len(long)+5+200 {
		t.Errorf("after a reset delivered %d bytes, %v, want the file from its start", len(got), err)
	}
}
