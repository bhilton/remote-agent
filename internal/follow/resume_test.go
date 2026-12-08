package follow

import (
	"bytes"
	"compress/flate"
	"encoding/base64"
	"encoding/json"
	"fmt"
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

// The file under the name has the identity the cursor knows and starts
// with the same bytes, as a log does that begins with a banner each time it
// is written. It is another content all the same, and what the cursor
// counted as delivered is not in it.
func TestResumeAfterARewriteThatStartsAlike(t *testing.T) {
	d := newLogDir(t)
	header := strings.Repeat("#", 2*prefixLength) + "\n"
	d.write("app.log", header+"one\n")
	cursor := d.cursorAfter("app.log")
	rewritten := header + "two\nthree\n"
	d.write("app.log", rewritten)

	f := d.follower(cursor, "app.log")
	d.expect(f, fmt.Sprintf("lost app.log@%d", len(header)+4), "found 1 app.log@0", fmt.Sprintf(`data 1 @0 "%d bytes"`, len(rewritten)))
}

// While the client was away the log was rotated more than once, which is
// what a long absence looks like. With a pattern that matches the rotated
// names nothing is left out: the file the cursor knew goes on under its new
// name, and the files in between are new files.
func TestResumeAfterTwoRotationsWithinAPattern(t *testing.T) {
	d := newLogDir(t)
	d.write("app.log", "one\n")
	cursor := d.cursorAfter("app.log*")
	d.append("app.log", "late\n")
	d.rename("app.log", "app.log.1")
	d.write("app.log", "middle\n")
	d.rename("app.log.1", "app.log.2")
	d.rename("app.log", "app.log.1")
	d.write("app.log", "new\n")

	f := d.follower(cursor, "app.log*")
	d.expect(f, "found 1 app.log.2@4", "found 2 app.log@0", "found 3 app.log.1@0",
		`data 1 @4 "late\n"`, `data 2 @0 "new\n"`, `data 3 @0 "middle\n"`)
	d.expect(f)
}

// repack returns the cursor with its content changed, as an agent of
// another version would have made it.
func repack(t *testing.T, cursor string, change func(file map[string]any)) string {
	t.Helper()
	packed, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		t.Fatal(err)
	}
	var content struct {
		Version int              `json:"v"`
		Files   []map[string]any `json:"f"`
	}
	if err := json.NewDecoder(flate.NewReader(bytes.NewReader(packed))).Decode(&content); err != nil {
		t.Fatal(err)
	}
	for _, file := range content.Files {
		change(file)
	}
	var out bytes.Buffer
	packer, err := flate.NewWriter(&out, flate.BestSpeed)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.NewEncoder(packer).Encode(content); err != nil {
		t.Fatal(err)
	}
	if err := packer.Close(); err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(out.Bytes())
}

// The cursor is a contract with every client that holds one. A cursor that
// an agent made before the checksum of the last delivered bytes existed has
// none, and is still good: the file is then told by its identity and its
// start, as it was when the cursor was made. A field that this agent does
// not know is ignored, so that an older agent can take a newer cursor after
// a fallback.
func TestResumeWithACursorOfAnotherAgentVersion(t *testing.T) {
	d := newLogDir(t)
	d.write("app.log", "one\n")
	cursor := d.cursorAfter("app.log")
	d.append("app.log", "two\n")

	hadChecksum := false
	older := repack(t, cursor, func(file map[string]any) {
		_, hadChecksum = file["t"]
		delete(file, "t")
	})
	if !hadChecksum {
		t.Error(`the cursor has no checksum of the last delivered bytes under "t", so this test removes nothing`)
	}
	f := d.follower(older, "app.log")
	d.expect(f, "found 1 app.log@4", `data 1 @4 "two\n"`)
	f.Close()

	newer := repack(t, cursor, func(file map[string]any) { file["zz"] = "a field of a later version" })
	f = d.follower(newer, "app.log")
	d.expect(f, "found 1 app.log@4", `data 1 @4 "two\n"`)
}
