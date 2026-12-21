package files

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bhilton/remote-agent/internal/fileio"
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

	target, err := filepath.Abs(filepath.Join(base, "outside"))
	if err != nil {
		t.Fatal(err)
	}
	// Keep the temporary directory out of cmd.exe's command line.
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
	requireSubstitute(t, link, `\??\`+target)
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

func requireSubstitute(t *testing.T, path, want string) string {
	t.Helper()
	// Read the entry itself even when the junction leads to a mounted folder.
	h, err := fileio.OpenHandle(path, 0, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer windows.CloseHandle(h)
	var buf [windows.MAXIMUM_REPARSE_DATA_BUFFER_SIZE]byte
	var n uint32
	if err := windows.DeviceIoControl(h, windows.FSCTL_GET_REPARSE_POINT, nil, 0, &buf[0], uint32(len(buf)), &n, nil); err != nil {
		t.Fatalf("FSCTL_GET_REPARSE_POINT %s: %v", path, err)
	}
	got := mountSubstitute(buf[:n])
	t.Logf("%s substitute=%q", filepath.Base(path), got)
	if !strings.EqualFold(got, want) {
		t.Errorf("%s: expected substitute %q", path, want)
	}
	return got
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

// TestTraversalMounts reads a stationary fixture. Only traversal.ps1 on
// disposable hosted runners opts into removing its three child junctions.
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

	remove := os.Getenv("M719_REMOVE_JUNCTIONS") == "1"
	if remove && os.Getenv("M719_RUNNER") != "github-hosted" {
		t.Fatal("junction removal requires a GitHub-hosted runner")
	}
	missing := filepath.Join(base, "missing")
	mount := filepath.Join(work, "mount")
	requireAbsentEntry(t, missing)
	type redirect struct{ name, target string }
	junctions := []redirect{
		{"junction", filepath.Join(base, "outside")},
		{"dangling", missing},
		{"via-mount", mount},
	}
	targets := append(junctions, redirect{"mount", strings.TrimPrefix(want, `\\?\`)})
	for _, entry := range targets {
		name := entry.name
		path := filepath.Join(work, name)
		requireMountTag(t, path)
		// A failed query does not identify a junction. Only the mounted
		// volume has an independently established expected volume name.
		volume, err := fixtureVolume(path)
		t.Logf("%s GetVolumeNameForVolumeMountPoint: %q (%v)", name, volume, err)
		raw := requireSubstitute(t, path, `\??\`+entry.target)
		if name == "mount" {
			if err != nil || !strings.EqualFold(volume, want) {
				t.Fatalf("expected mounted volume %q", want)
			}
			// Match the raw GUID's case so a spelling difference cannot
			// mask acceptance of a volume substitute.
			if childJunctionTarget(raw, strings.TrimPrefix(raw, `\??\`)) {
				t.Fatal("accepted the mounted volume as a child junction")
			}
		} else if remove && !childJunctionTarget(raw, entry.target) {
			t.Fatalf("refused child junction %s", name)
		}
	}

	checkSentinels := func() {
		requireContent(t, filepath.Join(base, "outside", "sentinel"), "keep")
		requireContent(t, filepath.Join(mount, "sentinel"), "mounted")
	}
	t.Cleanup(checkSentinels)
	checkSentinels()
	via := filepath.Join(work, "via-mount", "sentinel")
	requireContent(t, via, "mounted")
	for _, entry := range targets {
		name := entry.name
		for _, path := range []string{"work/" + name, "work/" + name + "/nested"} {
			if stop, err := probePath(base, path); stop != name || err != windows.ERROR_REPARSE_POINT_ENCOUNTERED {
				t.Errorf("%s: expected reparse point refusal at %s, stopped at %q (%v)", path, name, stop, err)
			}
		}
		if err := probeStep(work, name); err != windows.ERROR_REPARSE_POINT_ENCOUNTERED {
			t.Errorf("child %s: expected reparse point refusal, got %v", name, err)
		}
	}

	requireContent(t, via, "mounted")
	// A nonfatal failure anywhere in preflight must prevent every removal.
	if !remove || t.Failed() {
		return
	}
	for _, entry := range junctions {
		path := filepath.Join(work, entry.name)
		p, err := windows.UTF16PtrFromString(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := windows.RemoveDirectory(p); err != nil {
			t.Fatalf("RemoveDirectory %s: %v", path, err)
		}
		requireAbsentEntry(t, path)
		requireAbsentEntry(t, missing)
		checkSentinels()
		volume, err := fixtureVolume(mount)
		if err != nil || !strings.EqualFold(volume, want) {
			t.Fatalf("after removing %s: volume %q (%v), want %q", entry.name, volume, err, want)
		}
		t.Logf("removed %s, missing still absent, sentinels intact on fixture and %s", entry.name, volume)
	}
	t.Log("M719 child junction removals complete")
}

// Stat follows a dangling link and can report absence while the name remains.
func requireAbsentEntry(t *testing.T, path string) {
	t.Helper()
	if _, err := fixtureEntry(path); err != windows.ERROR_FILE_NOT_FOUND {
		t.Fatalf("FindFirstFile %s: got %v, want ERROR_FILE_NOT_FOUND", path, err)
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
