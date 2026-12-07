package follow

import (
	"bytes"
	"compress/flate"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

// encodeVersion returns a cursor as an agent with another format would
// make it.
func encodeVersion(t *testing.T, version int) string {
	t.Helper()
	var packed bytes.Buffer
	packer, err := flate.NewWriter(&packed, flate.BestSpeed)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.NewEncoder(packer).Encode(cursorContent{Version: version}); err != nil {
		t.Fatal(err)
	}
	if err := packer.Close(); err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(packed.Bytes())
}

// cursorAfter follows the patterns once and returns the cursor from there,
// as a client has it whose connection then broke.
func (d *logDir) cursorAfter(patterns ...string) string {
	d.t.Helper()
	f := d.follower("", patterns...)
	d.pass(f)
	cursor := f.Cursor()
	f.Close()
	return cursor
}

func TestResumeGoesOnWhereTheCursorStood(t *testing.T) {
	d := newLogDir(t)
	d.write("a.log", "one\n")
	d.write("b.log", "bee\n")
	cursor := d.cursorAfter("*.log")

	d.append("a.log", "two\n")
	d.write("c.log", "sea\n")
	f := d.follower(cursor, "*.log")
	d.expect(f, "found 1 a.log@4", "found 2 b.log@4", "found 3 c.log@0", `data 1 @4 "two\n"`, `data 3 @0 "sea\n"`)
	d.expect(f)
}

// A cursor from before any pass, or of a request for other files, starts
// from the beginning.
func TestResumeWithACursorThatNamesNothing(t *testing.T) {
	d := newLogDir(t)
	d.write("a.log", "one\n")
	empty := d.follower("", "nothing").Cursor()
	f := d.follower(empty, "a.log")
	d.expect(f, "found 1 a.log@0", `data 1 @0 "one\n"`)

	other := d.cursorAfter("a.log")
	d.write("b.log", "bee\n")
	f = d.follower(other, "b.log")
	d.expect(f, "found 1 b.log@0", `data 1 @0 "bee\n"`)
}

// The log was rotated while no one followed. What it got before the
// rotation is still owed to the client, and is in the renamed file.
func TestResumeAfterRotation(t *testing.T) {
	d := newLogDir(t)
	d.write("app.log", "one\n")
	cursor := d.cursorAfter("app.log")
	d.append("app.log", "tail\n")
	d.rename("app.log", "app.log.1")
	d.write("app.log", "new\n")

	f := d.follower(cursor, "app.log")
	d.expect(f, "found 1 app.log@4", "found 2 app.log@0", `data 1 @4 "tail\n"`, "rotated 1@9", `data 2 @0 "new\n"`)
	d.expect(f)
}

func TestResumeAfterRotationWithinAPattern(t *testing.T) {
	d := newLogDir(t)
	d.write("app.log", "one\n")
	cursor := d.cursorAfter("app.log*")
	d.append("app.log", "tail\n")
	d.rename("app.log", "app.log.1")
	d.write("app.log", "new\n")

	f := d.follower(cursor, "app.log*")
	d.expect(f, "found 1 app.log.1@4", "found 2 app.log@0", `data 1 @4 "tail\n"`, `data 2 @0 "new\n"`)
	d.expect(f)
}

// The file is gone, so whatever it got after the cursor cannot be
// delivered. The client is told, and the file that has the name now is
// followed from its start.
func TestResumeReportsWhatIsLost(t *testing.T) {
	d := newLogDir(t)
	d.write("app.log", "one\n")
	cursor := d.cursorAfter("app.log")
	d.remove("app.log")
	f := d.follower(cursor, "app.log")
	d.expect(f, "lost app.log@4")

	d.write("app.log", "new\n")
	d.expect(f, "found 1 app.log@0", `data 1 @0 "new\n"`)
}

// The file under the name has the identity the cursor knows, but not the
// content: it was emptied and written again past the old offset, or the
// operating system gave the identity of the removed file to a new one.
// Going on at the offset would leave out the start of the new content.
func TestResumeDoesNotTrustTheIdentityAlone(t *testing.T) {
	d := newLogDir(t)
	d.write("app.log", "one\n")
	cursor := d.cursorAfter("app.log")
	d.write("app.log", "another file\n")

	f := d.follower(cursor, "app.log")
	d.expect(f, "lost app.log@4", "found 1 app.log@0", `data 1 @0 "another file\n"`)
}

func TestResumeAfterTruncation(t *testing.T) {
	d := newLogDir(t)
	d.write("app.log", "one\ntwo\n")
	cursor := d.cursorAfter("app.log")
	d.write("app.log", "x\n")

	f := d.follower(cursor, "app.log")
	d.expect(f, "found 1 app.log@8", "truncated 1", `data 1 @0 "x\n"`)
}

// The checksum in a cursor covers the start of the file only, so a cursor
// stays small however much was delivered.
func TestCursorStaysSmall(t *testing.T) {
	d := newLogDir(t)
	d.write("app.log", strings.Repeat("a line of a log file\n", 5000))
	if cursor := d.cursorAfter("app.log"); len(cursor) > 400 {
		t.Errorf("the cursor for one file has %d characters, want a few hundred at most", len(cursor))
	}
}
