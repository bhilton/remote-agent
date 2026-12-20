package files

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
	requireMountTag(t, link)
	requireOutsideJunction(t, base, link)
	if stopped, err := probePath(base, "work/junction/nested"); stopped != "junction" || err != windows.ERROR_REPARSE_POINT_ENCOUNTERED {
		t.Fatalf("expected reparse point refusal at junction, stopped at %q (%v)", stopped, err)
	}
}

func requireMountTag(t *testing.T, link string) {
	t.Helper()
	entry, err := fixtureEntry(link)
	if err != nil {
		t.Fatal(err)
	}
	const attrs = windows.FILE_ATTRIBUTE_DIRECTORY | windows.FILE_ATTRIBUTE_REPARSE_POINT
	t.Logf("%s attributes=%#x tag=%#x", filepath.Base(link), entry.FileAttributes, entry.Reserved0)
	if entry.FileAttributes&attrs != attrs || entry.Reserved0 != windows.IO_REPARSE_TAG_MOUNT_POINT {
		t.Fatalf("unexpected attributes or tag for %s", link)
	}
}

func requireOutsideJunction(t *testing.T, base, link string) {
	t.Helper()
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
}

// TestTraversalMounts only reads the fixture prepared by traversal.ps1.
func TestTraversalMounts(t *testing.T) {
	base := os.Getenv("M719_MOUNT_FIXTURE")
	if base == "" {
		t.Skip("set M719_MOUNT_FIXTURE to the prepared mount fixture")
	}
	want := os.Getenv("M719_MOUNT_VOLUME")
	if !filepath.IsAbs(base) || want == "" {
		t.Fatal("need an absolute fixture path and M719_MOUNT_VOLUME")
	}
	work := filepath.Join(base, "work")
	requireOutsideJunction(t, base, filepath.Join(work, "junction"))
	if _, err := os.Stat(filepath.Join(work, "dangling")); !os.IsNotExist(err) {
		t.Fatalf("expected dangling junction to have no target, got %v", err)
	}

	names := []string{"junction", "dangling", "mount"}
	for _, name := range names {
		path := filepath.Join(work, name)
		requireMountTag(t, path)
		// A failed query does not identify a junction. Only the mounted
		// volume has an independently established expected volume name.
		volume, err := fixtureVolume(path)
		t.Logf("%s GetVolumeNameForVolumeMountPoint: %q (%v)", name, volume, err)
		if name == "mount" && (err != nil || !strings.EqualFold(volume, want)) {
			t.Fatalf("expected mounted volume %q", want)
		}
	}

	checkSentinels := func() {
		requireContent(t, filepath.Join(base, "outside", "sentinel"), "keep")
		requireContent(t, filepath.Join(work, "mount", "sentinel"), "mounted")
	}
	checkSentinels()
	t.Cleanup(checkSentinels)
	for _, name := range names {
		for _, path := range []string{"work/" + name, "work/" + name + "/nested"} {
			if stop, err := probePath(base, path); stop != name || err != windows.ERROR_REPARSE_POINT_ENCOUNTERED {
				t.Errorf("%s: expected reparse point refusal at %s, stopped at %q (%v)", path, name, stop, err)
			}
		}
		if err := probeStep(work, name); err != windows.ERROR_REPARSE_POINT_ENCOUNTERED {
			t.Errorf("child %s: expected reparse point refusal, got %v", name, err)
		}
	}
}

func fixtureVolume(path string) (string, error) {
	p, err := windows.UTF16PtrFromString(path + "\\")
	if err != nil {
		return "", err
	}
	var volume [windows.MAX_PATH]uint16
	if err := windows.GetVolumeNameForVolumeMountPoint(p, &volume[0], uint32(len(volume))); err != nil {
		return "", err
	}
	return windows.UTF16ToString(volume[:]), nil
}
