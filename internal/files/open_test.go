package files

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// writeFile creates or replaces a file and closes it again, as a program
// does that is about to rotate its log.
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func appendTo(t *testing.T, path, content string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.WriteString(content); err != nil {
		t.Fatal(err)
	}
}

// openHeld opens a file as the agent does and closes it when the test ends.
func openHeld(t *testing.T, path string) *os.File {
	t.Helper()
	file, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	return file
}

func inspect(t *testing.T, file *os.File) Held {
	t.Helper()
	held, err := Inspect(file)
	if err != nil {
		t.Fatal(err)
	}
	return held
}

func readRest(t *testing.T, file *os.File) string {
	t.Helper()
	data, err := io.ReadAll(file)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// A program rotates its log by renaming it and starting a new file under the
// old name. The agent, which has the log open, must not be in the way, must
// still get what is appended to the renamed file, and must see that the name
// now belongs to another file.
func TestAFileTheAgentHoldsCanBeRenamed(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	rotated := filepath.Join(dir, "app.log.1")
	writeFile(t, path, "one\n")
	held := openHeld(t, path)
	before := inspect(t, held)

	if err := os.Rename(path, rotated); err != nil {
		t.Fatalf("the owner cannot rename a file that the agent has open: %v", err)
	}
	appendTo(t, rotated, "two\n")
	if got := readRest(t, held); got != "one\ntwo\n" {
		t.Errorf("the held file delivered %q, want what was written before and after the rename", got)
	}
	after := inspect(t, held)
	if after.Identity != before.Identity || !after.Linked || after.Size != 8 {
		t.Errorf("after the rename the held file is %+v, want identity %v, linked, 8 bytes", after, before.Identity)
	}
	if id, err := IdentityAt(rotated); err != nil || id != before.Identity {
		t.Errorf("the identity at the new name is %v (%v), want %v", id, err, before.Identity)
	}

	writeFile(t, path, "new\n")
	if id, err := IdentityAt(path); err != nil || id == before.Identity {
		t.Errorf("the new file under the old name has identity %v (%v), want one that differs from %v", id, err, before.Identity)
	}
}

// A program may also remove its log and start a new one. The agent still
// holds the old file then: it must be able to read it to its end, must see
// that it has no name any more, and must not keep the name from being used
// again.
func TestAFileTheAgentHoldsCanBeRemoved(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeFile(t, path, "one\n")
	held := openHeld(t, path)

	if err := os.Remove(path); err != nil {
		t.Fatalf("the owner cannot remove a file that the agent has open: %v", err)
	}
	if state := inspect(t, held); state.Linked {
		t.Errorf("the removed file is reported as %+v, want it not linked", state)
	}
	if got := readRest(t, held); got != "one\n" {
		t.Errorf("the removed file delivered %q, want its content", got)
	}
	if err := os.WriteFile(path, []byte("new\n"), 0o644); err != nil {
		t.Errorf("the name of a removed file cannot be used again while the agent holds the file: %v", err)
	}
}

// The directory of a removed file can be removed as well while the agent
// still holds the file.
func TestTheDirectoryOfAHeldFileCanBeRemoved(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "app.log")
	writeFile(t, path, "one\n")
	openHeld(t, path)
	if err := os.RemoveAll(dir); err != nil {
		t.Errorf("the directory of a file that the agent has open cannot be removed: %v", err)
	}
}

// A program that writes a log keeps it open and does not flush it. The
// agent must see every byte as soon as it is written.
func TestAHeldFileShowsWhatItsWriterHasNotFlushed(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writer, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	held := openHeld(t, path)
	for round, want := range []int64{5, 10, 15} {
		if _, err := writer.WriteString("line\n"); err != nil {
			t.Fatal(err)
		}
		if state := inspect(t, held); state.Size != want {
			t.Errorf("round %d: the held file has %d bytes, want %d", round, state.Size, want)
		}
		if got := readRest(t, held); got != "line\n" {
			t.Errorf("round %d: the held file delivered %q, want the new line", round, got)
		}
		reportSizesByName(t, dir, path, want)
	}
}

// reportSizesByName logs what the operating system says about the size of a
// file when asked by name. The size in a directory listing can lag behind on
// Windows while the writer has the file open.
func reportSizesByName(t *testing.T, dir, path string, want int64) {
	t.Helper()
	if info, err := os.Stat(path); err != nil || info.Size() != want {
		t.Errorf("os.Stat reports %v (%v), want %d bytes", info, err, want)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("directory listing: %s has %d bytes, the file has %d", entry.Name(), info.Size(), want)
	}
}

// A file that is emptied in place keeps its identity, and the agent sees the
// new size on the file it holds.
func TestAHeldFileShowsThatItWasTruncated(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	writeFile(t, path, "one\ntwo\n")
	held := openHeld(t, path)
	before := inspect(t, held)
	if err := os.Truncate(path, 0); err != nil {
		t.Fatalf("the owner cannot truncate a file that the agent has open: %v", err)
	}
	if after := inspect(t, held); after.Size != 0 || after.Identity != before.Identity || !after.Linked {
		t.Errorf("after truncation the held file is %+v, want 0 bytes and the identity %v", after, before.Identity)
	}
}

// This is why Open exists. A file opened with os.Open cannot be renamed on
// Windows, so an agent that used it would stop log rotation.
func TestAFileOpenedPlainlyCannotBeRenamedOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("every open file can be renamed on this operating system")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeFile(t, path, "one\n")
	plain, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	if err := os.Rename(path, path+".1"); err == nil {
		t.Error("the rename succeeded; os.Open now shares for deletion, and Open may no longer be needed")
	}
}

func TestIdentityAsText(t *testing.T) {
	id := Identity{Volume: 0x1f, Index: 0xffffffffffffffff}
	back, err := ParseIdentity(id.String())
	if err != nil || back != id {
		t.Errorf("ParseIdentity(%q) = %v (%v), want %v", id.String(), back, err, id)
	}
	for _, wrong := range []string{"", "1f", "x-1", "1-", "1-2-3"} {
		if _, err := ParseIdentity(wrong); err == nil {
			t.Errorf("ParseIdentity(%q) succeeded, want an error", wrong)
		}
	}
}
