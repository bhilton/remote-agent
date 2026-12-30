package files

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
)

func sumOf(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

// names returns the names of everything in a directory.
func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, entry := range entries {
		found = append(found, entry.Name())
	}
	return found
}

func TestWriteCreatesAndReplaces(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.txt")
	written, err := Write(path, strings.NewReader("first"), WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !written.Created || written.SHA256 != sumOf("first") || written.Info.Size != 5 || written.Info.Type != TypeFile {
		t.Errorf("the first write reports %+v, want a created file of 5 bytes with its checksum", written)
	}
	written, err = Write(path, strings.NewReader("second!"), WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if written.Created || written.Info.Size != 7 {
		t.Errorf("the second write reports %+v, want a replaced file of 7 bytes", written)
	}
	if content, err := os.ReadFile(path); err != nil || string(content) != "second!" {
		t.Errorf("the file holds %q (%v), want the second content", content, err)
	}
	if got := names(t, dir); !slices.Equal(got, []string{"config.txt"}) {
		t.Errorf("the directory holds %v, want only the file", got)
	}
}

func TestWritesShareMissingParents(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "suite", "input")
	for _, name := range []string{"first", "second"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(dir, name)
			written, err := Write(path, strings.NewReader(name), WriteOptions{CreateParents: true})
			if err != nil || !written.Created {
				t.Fatalf("write %s: created %v (%v)", name, written.Created, err)
			}
			requireContent(t, path, name)
		})
	}
}

func TestUploadDigit(t *testing.T) {
	for base, want := range map[string]string{
		"config.txt":                  "0",
		".hidden":                     "0",
		".0-UpLoAd-123":               "1",
		".1-upload-456":               "0",
		"0-UPLO~1":                    "1",
		"1-uplo~1":                    "0",
		". . 0-UPLO~2":                "1",
		strings.Repeat("a", 255):      "0",
		"0" + strings.Repeat("界", 84): "1",
	} {
		if got := uploadDigit(base); got != want {
			t.Errorf("uploadDigit(%q) = %q, want %q", base, got, want)
		}
	}
}

func uploadExample(digit string) string {
	if runtime.GOOS == "windows" {
		return digit + "ABCDEFG.UPL"
	}
	return "." + digit + "-upload-123"
}

func isUpload(name, digit string) bool {
	pattern := `^\.` + digit + `-upload-[0-9]+$`
	if runtime.GOOS == "windows" {
		pattern = "^" + digit + `[A-Z2-7]{7}\.UPL$`
	}
	ok, _ := regexp.MatchString(pattern, name)
	return ok
}

var errConnectionBroke = errors.New("the connection broke")

// failingReader delivers some content and then fails, as an upload does
// whose connection breaks.
type failingReader struct {
	delivered    bool
	duringUpload func()
}

func (r *failingReader) Read(buffer []byte) (int, error) {
	// Observe the empty file and again after io.Copy writes the first chunk.
	if r.duringUpload != nil {
		r.duringUpload()
	}
	if r.delivered {
		return 0, errConnectionBroke
	}
	r.delivered = true
	return copy(buffer, "partial"), nil
}

func TestWriteThatBreaksOffLeavesNothing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, uploadExample("0"))
	body := &failingReader{duringUpload: func() {
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("destination during creation: %v, want no file", err)
		}
		if got := names(t, dir); len(got) != 1 || !isUpload(got[0], "1") {
			t.Errorf("during creation got %q, want only a temporary file with digit 1", got)
		}
	}}
	if _, err := Write(path, body, WriteOptions{}); !errors.Is(err, errConnectionBroke) {
		t.Fatalf("write returned %v, want the error of the reader", err)
	}
	if got := names(t, dir); len(got) != 0 {
		t.Errorf("the directory holds %v, want nothing", got)
	}
}

// An upload that breaks off must change nothing: the old file stays, and no
// partial file is left next to it.
func TestWriteThatBreaksOffKeepsTheReplacedFile(t *testing.T) {
	dir := t.TempDir()
	base := uploadExample("1")
	path := filepath.Join(dir, base)
	writeFile(t, path, "old")
	body := &failingReader{duringUpload: func() {
		requireContent(t, path, "old")
		if got := names(t, dir); len(got) != 2 || !isUpload(got[0], "0") || got[1] != base {
			t.Errorf("during replacement got %q, want a temporary file with digit 0 and %q", got, base)
		}
	}}
	if _, err := Write(path, body, WriteOptions{}); !errors.Is(err, errConnectionBroke) {
		t.Fatalf("write returned %v, want the error of the reader", err)
	}
	requireContent(t, path, "old")
	if got := names(t, dir); !slices.Equal(got, []string{base}) {
		t.Errorf("the directory holds %v, want only the file", got)
	}
}

// A name that the file system cannot hold is wrong whatever is on disk: one
// with a character Windows reserves, and elsewhere one longer than a name
// may be. It was once reported like a failure of the disk.
func TestKindOfANameTheFileSystemRefuses(t *testing.T) {
	name := strings.Repeat("n", 300)
	if runtime.GOOS == "windows" {
		name = "a|b"
	}
	path := filepath.Join(t.TempDir(), name)
	if _, err := Stat(path); KindOf(err) != KindInvalid {
		t.Errorf("stat: got %v (kind %d), want kind %d", err, KindOf(err), KindInvalid)
	}
	if _, _, err := OpenRegular(path); KindOf(err) != KindInvalid {
		t.Errorf("open: got %v (kind %d), want kind %d", err, KindOf(err), KindInvalid)
	}
	if _, err := Write(path, strings.NewReader("x"), WriteOptions{}); KindOf(err) != KindInvalid {
		t.Errorf("write: got %v (kind %d), want kind %d", err, KindOf(err), KindInvalid)
	}
	if _, _, err := MakeDirectory(path, false); KindOf(err) != KindInvalid {
		t.Errorf("mkdir: got %v (kind %d), want kind %d", err, KindOf(err), KindInvalid)
	}
}

// A missing directory on the way to a path is "not found" on every system.
// Go names the Windows error for it ENOTDIR, which once made it "not a
// directory" there.
func TestKindOfAPathThroughWhatIsMissingOrAFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Stat(filepath.Join(dir, "missing", "below")); KindOf(err) != KindNotFound {
		t.Errorf("below a missing directory: got %v, want not found", err)
	}
	if _, _, err := OpenRegular(filepath.Join(dir, "missing", "below")); KindOf(err) != KindNotFound {
		t.Errorf("opening below a missing directory: got %v, want not found", err)
	}
	// Below a file: Unix says that the file is no directory. Windows does
	// not tell this from a missing directory.
	want := KindNotADirectory
	if runtime.GOOS == "windows" {
		want = KindNotFound
	}
	if _, err := Stat(filepath.Join(file, "below")); KindOf(err) != want {
		t.Errorf("below a file: got %v (kind %d), want kind %d", err, KindOf(err), want)
	}
}

func TestWriteRefusesWhatIsNotAFile(t *testing.T) {
	dir := t.TempDir()
	if _, err := Write(dir, strings.NewReader("x"), WriteOptions{}); KindOf(err) != KindNotAFile {
		t.Errorf("writing over a directory: got %v, want ErrNotAFile", err)
	}
	_, err := Write(filepath.Join(dir, "missing", "file"), strings.NewReader("x"), WriteOptions{})
	if KindOf(err) != KindNotFound {
		t.Errorf("writing into a missing directory: got %v, want a not-found error", err)
	}
}

func TestWriteSetsAndKeepsTheMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no permission bits")
	}
	path := filepath.Join(t.TempDir(), "run.sh")
	executable := fs.FileMode(0o750)
	written, err := Write(path, strings.NewReader("#!/bin/sh\n"), WriteOptions{Mode: &executable})
	if err != nil || written.Info.Mode != "0750" {
		t.Fatalf("a new file with a mode: %+v (%v), want mode 0750", written, err)
	}
	written, err = Write(path, strings.NewReader("#!/bin/sh\nexit 0\n"), WriteOptions{})
	if err != nil || written.Info.Mode != "0750" {
		t.Errorf("a replaced file: %+v (%v), want it to keep mode 0750", written, err)
	}
	other := filepath.Join(filepath.Dir(path), "plain")
	written, err = Write(other, strings.NewReader("x"), WriteOptions{})
	if err != nil || written.Info.Mode != "0644" {
		t.Errorf("a new file without a mode: %+v (%v), want mode 0644", written, err)
	}
}

func TestOpenRegularAndChecksum(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "data")
	writeFile(t, path, "hello")
	file, size, err := OpenRegular(path)
	if err != nil || size != 5 {
		t.Fatalf("OpenRegular: size %d (%v), want 5", size, err)
	}
	_ = file.Close()
	if _, _, err := OpenRegular(dir); KindOf(err) != KindNotAFile {
		t.Errorf("opening a directory: got %v, want ErrNotAFile", err)
	}
	if _, _, err := OpenRegular(filepath.Join(dir, "missing")); KindOf(err) != KindNotFound {
		t.Errorf("opening a missing file: got %v, want a not-found error", err)
	}
	size, sum, err := Checksum(context.Background(), path)
	if err != nil || size != 5 || sum != sumOf("hello") {
		t.Errorf("Checksum = %d, %s (%v), want 5 and the checksum of the content", size, sum, err)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := Checksum(cancelled, path); !errors.Is(err, context.Canceled) {
		t.Errorf("Checksum for a client that is gone: got %v, want it to stop", err)
	}
}

// tree builds a small directory tree and returns its root.
func tree(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "tree")
	for _, dir := range []string{"logs/old", "empty"} {
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(dir)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, content := range map[string]string{
		"readme.txt":         "read me",
		"logs/app.log":       "line 1\nline 2\n",
		"logs/old/app.log.1": "old line\n",
		"logs/old/notes.txt": "",
	} {
		writeFile(t, filepath.Join(root, filepath.FromSlash(name)), content)
	}
	return root
}

// listed returns the entries of a listing as "type path size", with the
// path relative to root and with forward slashes.
func listed(t *testing.T, root string, opts ListOptions) []string {
	t.Helper()
	listing, err := OpenListing(root, opts)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	err = listing.Each(func(info Info) error {
		relative, err := filepath.Rel(root, info.Path)
		if err != nil {
			return err
		}
		lines = append(lines, info.Type+" "+filepath.ToSlash(relative)+" "+string(rune('0'+info.Size%10)))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return lines
}

func TestListing(t *testing.T) {
	root := tree(t)
	cases := map[string]struct {
		opts ListOptions
		want []string
	}{
		"one level": {ListOptions{}, []string{"directory empty 0", "directory logs 0", "file readme.txt 7"}},
		"recursive": {ListOptions{Recursive: true}, []string{
			"directory empty 0", "directory logs 0", "file logs/app.log 4", "directory logs/old 0",
			"file logs/old/app.log.1 9", "file logs/old/notes.txt 0", "file readme.txt 7",
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := listed(t, root, tc.opts); !slices.Equal(got, tc.want) {
				t.Errorf("got  %q\nwant %q", got, tc.want)
			}
		})
	}
}

func TestListingRefusesWhatCannotBeListed(t *testing.T) {
	root := tree(t)
	if _, err := OpenListing(filepath.Join(root, "readme.txt"), ListOptions{}); KindOf(err) != KindNotADirectory {
		t.Errorf("listing a file: got %v, want ErrNotADirectory", err)
	}
	if _, err := OpenListing(filepath.Join(root, "missing"), ListOptions{}); KindOf(err) != KindNotFound {
		t.Errorf("listing a missing directory: got %v, want a not-found error", err)
	}
}

// symlink makes a symbolic link, or skips the test where the account may
// not make one, which is the default on Windows.
func symlink(t *testing.T, target, link string) {
	t.Helper()
	// Windows reports a missing link privilege separately from access denied.
	const privilegeNotHeld = syscall.Errno(1314) // ERROR_PRIVILEGE_NOT_HELD
	err := os.Symlink(target, link)
	if runtime.GOOS == "windows" && (errors.Is(err, privilegeNotHeld) || errors.Is(err, fs.ErrPermission) || errors.Is(err, errors.ErrUnsupported)) {
		t.Skipf("cannot create symbolic links on Windows: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// A link to a directory further up would make a listing that followed it
// endless.
func TestListingReportsLinksAndDoesNotFollowThem(t *testing.T) {
	root := tree(t)
	symlink(t, root, filepath.Join(root, "empty", "up"))
	got := listed(t, filepath.Join(root, "empty"), ListOptions{Recursive: true})
	if !slices.Equal(got, []string{"symlink up 0"}) {
		t.Errorf("got %q, want the link alone", got)
	}
	if info, err := Stat(filepath.Join(root, "empty", "up")); err != nil || info.Type != TypeDirectory {
		t.Errorf("Stat of the link: %+v (%v), want the directory it points to", info, err)
	}
}

func TestListingReportsADirectoryItCannotRead(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs permission bits that apply to this account")
	}
	root := tree(t)
	closed := filepath.Join(root, "logs", "old")
	if err := os.Chmod(closed, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(closed, 0o755) })
	listing, err := OpenListing(root, ListOptions{Recursive: true})
	if err != nil {
		t.Fatal(err)
	}
	var problems, paths []string
	err = listing.Each(func(info Info) error {
		paths = append(paths, filepath.Base(info.Path))
		if info.Problem != "" {
			problems = append(problems, filepath.Base(info.Path))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"empty", "logs", "app.log", "old", "readme.txt"}; !slices.Equal(paths, want) || !slices.Equal(problems, []string{"old"}) {
		t.Errorf("listed %q with problems at %q, want %q with a problem at the closed directory alone", paths, problems, want)
	}
}

func TestMakeDirectory(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a", "b", "c")
	info, created, err := MakeDirectory(path, false)
	if err != nil || !created || info.Type != TypeDirectory {
		t.Fatalf("MakeDirectory = %+v, %v (%v), want a created directory", info, created, err)
	}
	if _, created, err = MakeDirectory(path, false); err != nil || created {
		t.Errorf("a second MakeDirectory: created %v (%v), want it to find the directory", created, err)
	}
	file := filepath.Join(root, "file")
	writeFile(t, file, "x")
	if _, _, err := MakeDirectory(file, false); KindOf(err) != KindNotADirectory {
		t.Errorf("a directory where a file is: got %v, want ErrNotADirectory", err)
	}
}

func TestRemove(t *testing.T) {
	root := tree(t)
	if err := Remove(filepath.Join(root, "missing"), true); KindOf(err) != KindNotFound {
		t.Errorf("removing what is not there: got %v, want a not-found error", err)
	}
	if err := Remove(filepath.Join(root, "logs"), false); KindOf(err) != KindNotEmpty {
		t.Errorf("removing a full directory alone: got %v, want ErrNotEmpty", err)
	}
	for _, step := range []struct {
		path      string
		recursive bool
	}{{"readme.txt", false}, {"empty", false}, {"logs", true}} {
		path := filepath.Join(root, step.path)
		if err := Remove(path, step.recursive); err != nil {
			t.Errorf("removing %s: %v", step.path, err)
		}
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s is still there after its removal (%v)", step.path, err)
		}
	}
}

func TestRemoveTakesTheLinkAndNotItsTarget(t *testing.T) {
	root := tree(t)
	link := filepath.Join(root, "link")
	symlink(t, filepath.Join(root, "logs"), link)
	if err := Remove(link, true); err != nil {
		t.Fatal(err)
	}
	if got := names(t, filepath.Join(root, "logs")); len(got) != 2 {
		t.Errorf("the target of the removed link holds %v, want it untouched", got)
	}
}

// Remove refuses the root of a file system. The check is tested by itself:
// a test that asked Remove for a real root would rely on the very check it
// tests.
func TestIsRoot(t *testing.T) {
	directory := t.TempDir()
	root := filepath.VolumeName(directory) + string(filepath.Separator)
	if !isRoot(root) {
		t.Errorf("isRoot(%q) is false, want true", root)
	}
	for _, path := range []string{directory, filepath.Join(root, "x")} {
		if isRoot(path) {
			t.Errorf("isRoot(%q) is true, want false", path)
		}
	}
}

func TestCleanPath(t *testing.T) {
	absolute := filepath.Join(t.TempDir(), "a")
	if got, err := CleanPath(absolute + string(filepath.Separator) + "." + string(filepath.Separator)); err != nil || got != absolute {
		t.Errorf("CleanPath = %q (%v), want %q", got, err, absolute)
	}
	for _, wrong := range []string{"", "relative/path", "./x", absolute + "\x00"} {
		if _, err := CleanPath(wrong); KindOf(err) != KindInvalid {
			t.Errorf("CleanPath(%q): got %v, want the path refused", wrong, err)
		}
	}
}

// MkdirAll can itself return ErrExist when a dangling link blocks a
// parent. Only the final mkdir can report an occupied destination.
func TestExclusiveDirectoryBlockedParent(t *testing.T) {
	root := t.TempDir()
	link := filepath.Join(root, "parent")
	symlink(t, filepath.Join(root, "absent"), link)
	if _, created, err := MakeDirectory(filepath.Join(link, "leaf"), true); err == nil || created || KindOf(err) == KindAlreadyExists {
		t.Errorf("blocked parent: created %v (%v), want a parent error", created, err)
	}
}
