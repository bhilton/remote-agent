package follow

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/bhilton/remote-agent/internal/files"
)

func TestFollowsFilesThatMatchAndThoseThatAppearLater(t *testing.T) {
	d := newLogDir(t)
	d.write("a.log", "one\n")
	if err := os.Mkdir(d.path("dir.log"), 0o755); err != nil {
		t.Fatal(err)
	}
	f := d.follower("", "*.log", "exact.txt")
	d.expect(f, "found 1 a.log@0", `data 1 @0 "one\n"`)
	d.expect(f)

	d.append("a.log", "two\n")
	d.expect(f, `data 1 @4 "two\n"`)

	d.write("b.log", "bee\n")
	d.write("exact.txt", "exact\n")
	d.write("other.txt", "not asked for\n")
	d.expect(f, "found 2 b.log@0", "found 3 exact.txt@0", `data 2 @0 "bee\n"`, `data 3 @0 "exact\n"`)
	d.expect(f)
}

// A program renames its log and goes on writing to it for a moment, until
// it has started the new file. Nothing of that may be missed, and the old
// file is given up only once the new one is there.
func TestRotationByRename(t *testing.T) {
	d := newLogDir(t)
	d.write("app.log", "one\n")
	f := d.follower("", "app.log")
	d.expect(f, "found 1 app.log@0", `data 1 @0 "one\n"`)

	d.rename("app.log", "app.log.1")
	d.append("app.log.1", "late\n")
	d.expect(f, `data 1 @4 "late\n"`)

	d.append("app.log.1", "later\n")
	d.write("app.log", "new\n")
	d.expect(f, "found 2 app.log@0", `data 1 @9 "later\n"`, "rotated 1@15", `data 2 @0 "new\n"`)
	d.append("app.log.1", "no longer followed\n")
	d.append("app.log", "newer\n")
	d.expect(f, `data 2 @4 "newer\n"`)
}

// With a pattern that also matches the rotated name, the rotated file is
// still one the client asked for. It must be kept, and not be found as a
// new file and delivered again from its start.
func TestRotationWithinAPattern(t *testing.T) {
	d := newLogDir(t)
	d.write("app.log", "one\n")
	f := d.follower("", "app.log*")
	d.expect(f, "found 1 app.log@0", `data 1 @0 "one\n"`)

	d.rename("app.log", "app.log.1")
	d.write("app.log", "new\n")
	d.expect(f, "renamed 1 app.log.1", "found 2 app.log@0", `data 2 @0 "new\n"`)

	d.append("app.log.1", "late\n")
	d.rename("app.log.1", "app.log.2")
	d.rename("app.log", "app.log.1")
	d.expect(f, "renamed 1 app.log.2", "renamed 2 app.log.1", `data 1 @4 "late\n"`)
	d.expect(f)
}

func TestRemoval(t *testing.T) {
	d := newLogDir(t)
	d.write("app.log", "one\n")
	f := d.follower("", "app.log")
	d.expect(f, "found 1 app.log@0", `data 1 @0 "one\n"`)

	d.append("app.log", "last\n")
	d.remove("app.log")
	d.expect(f, `data 1 @4 "last\n"`, "removed 1@9")
	d.expect(f)

	d.write("app.log", "again\n")
	d.expect(f, "found 2 app.log@0", `data 2 @0 "again\n"`)
}

func TestTruncation(t *testing.T) {
	d := newLogDir(t)
	d.write("app.log", "one\ntwo\n")
	f := d.follower("", "app.log")
	d.expect(f, "found 1 app.log@0", `data 1 @0 "one\ntwo\n"`)

	d.write("app.log", "x\n")
	d.expect(f, "truncated 1", `data 1 @0 "x\n"`)
	d.append("app.log", "y\n")
	d.expect(f, `data 1 @2 "y\n"`)
}

// Two names of one file are one file.
func TestAFileWithTwoNamesIsFollowedOnce(t *testing.T) {
	d := newLogDir(t)
	d.write("a.log", "one\n")
	if err := os.Link(d.path("a.log"), d.path("b.log")); err != nil {
		t.Skipf("hard links cannot be made here: %v", err)
	}
	f := d.follower("", "*.log")
	d.expect(f, "found 1 a.log@0", `data 1 @0 "one\n"`)
	d.expect(f)
}

func TestAFileThatCannotBeOpenedIsReportedOnce(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs permission bits that apply to this account")
	}
	d := newLogDir(t)
	d.write("app.log", "one\n")
	if err := os.Chmod(d.path("app.log"), 0); err != nil {
		t.Fatal(err)
	}
	f := d.follower("", "app.log")
	d.expect(f, "error app.log")
	d.expect(f)
	if err := os.Chmod(d.path("app.log"), 0o644); err != nil {
		t.Fatal(err)
	}
	d.expect(f, "found 1 app.log@0", `data 1 @0 "one\n"`)
}

// A file larger than one pass delivers comes in several passes, each with
// its cursor, and other files get their turn in between.
func TestALargeFileIsDeliveredInSeveralPasses(t *testing.T) {
	d := newLogDir(t)
	large := strings.Repeat("0123456789abcdef", 3*passBudget/16)
	d.write("a.log", large)
	d.write("b.log", "small\n")
	f := d.follower("", "*.log")

	var delivered strings.Builder
	passes, order := 0, []int{}
	for {
		passes++
		_, more, err := f.Pass(func(event Event) error {
			if event.Kind == Data {
				order = append(order, event.File)
			}
			if event.Kind == Data && event.File == 1 {
				if event.Offset != int64(delivered.Len()) {
					return fmt.Errorf("data at offset %d, want %d", event.Offset, delivered.Len())
				}
				delivered.Write(event.Data)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if !more {
			break
		}
	}
	if delivered.String() != large {
		t.Errorf("%d bytes were delivered, want the %d of the file unchanged", delivered.Len(), len(large))
	}
	if passes < 3 {
		t.Errorf("the file came in %d passes, want at least 3", passes)
	}
	// The small file is not held up until the large one is through.
	inFirstPass := passBudget / chunkSize
	if len(order) <= inFirstPass || order[inFirstPass] != 2 {
		t.Errorf("the files of the data events were %v, want the small file right after the first pass of %d events", order, inFirstPass)
	}
}

func TestNoMoreFilesAreFollowedThanAllowed(t *testing.T) {
	d := newLogDir(t)
	for i := range MaxFiles + 2 {
		d.write(fmt.Sprintf("%04d.log", i), "x")
	}
	f := d.follower("", "*.log")
	found, problems := 0, 0
	for range 2 {
		for _, line := range d.pass(f) {
			switch {
			case strings.HasPrefix(line, "found"):
				found++
			case strings.HasPrefix(line, "error"):
				problems++
			}
		}
	}
	if found != MaxFiles || problems != 1 {
		t.Errorf("%d files were found and %d problems reported, want %d and one", found, problems, MaxFiles)
	}
}

func TestNewRefusesWhatItCannotFollow(t *testing.T) {
	d := newLogDir(t)
	for name, patterns := range map[string][]string{
		"no pattern":       {},
		"relative path":    {"logs/app.log"},
		"broken pattern":   {d.path("[a")},
		"too many pattern": strings.Split(strings.Repeat(d.path("x")+"\n", MaxPatterns+1), "\n")[:MaxPatterns+1],
	} {
		if _, err := New(patterns, ""); files.KindOf(err) != files.KindInvalid {
			t.Errorf("%s: got %v, want the request refused", name, err)
		}
	}
	for _, cursor := range []string{"x", "!!!", encodeVersion(t, 2)} {
		if _, err := New([]string{d.path("a")}, cursor); !errors.Is(err, ErrCursor) {
			t.Errorf("cursor %q: got %v, want ErrCursor", cursor, err)
		}
	}
}
