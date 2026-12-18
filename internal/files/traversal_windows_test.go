package files

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// FindFirstFile reports the entry itself for these fixed, literal names.
// A directory reparse point can redirect even when it is not a symlink.
func probeStep(parent, name string) error {
	entry, err := fixtureEntry(filepath.Join(parent, name))
	if err != nil {
		return err
	}
	if entry.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return windows.ERROR_REPARSE_POINT_ENCOUNTERED
	}
	if entry.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return ErrNotADirectory
	}
	return nil
}

func fixtureEntry(path string) (windows.Win32finddata, error) {
	var entry windows.Win32finddata
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return entry, err
	}
	h, err := windows.FindFirstFile(p, &entry)
	if err != nil {
		return entry, err
	}
	return entry, windows.FindClose(h)
}

// TestTraversalJunction checks a directory junction without mounting a volume.
func TestTraversalJunction(t *testing.T) {
	base := traversalFixture(t)

	cmd := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", `work\junction`, "outside")
	cmd.Dir = base
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v: %s", err, out)
	}
	link := filepath.Join(base, "work", "junction")
	t.Cleanup(func() {
		if err := os.Remove(link); err != nil {
			t.Error(err)
		}
	})
	entry, err := fixtureEntry(link)
	if err != nil {
		t.Fatal(err)
	}
	const attrs = windows.FILE_ATTRIBUTE_DIRECTORY | windows.FILE_ATTRIBUTE_REPARSE_POINT
	if entry.FileAttributes&attrs != attrs || entry.Reserved0 != windows.IO_REPARSE_TAG_MOUNT_POINT {
		t.Fatalf("unexpected junction attributes %#x, tag %#x", entry.FileAttributes, entry.Reserved0)
	}
	// Confirm the fixture redirects to the intended directory before probing.
	outside, err := os.Stat(filepath.Join(base, "outside"))
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := os.Stat(link)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(outside, resolved) {
		t.Fatal("junction does not target outside")
	}
	if stopped, err := probePath(base, "work/junction/nested"); stopped != "junction" || err != windows.ERROR_REPARSE_POINT_ENCOUNTERED {
		t.Fatalf("expected reparse point refusal at junction, stopped at %q (%v)", stopped, err)
	}
}
