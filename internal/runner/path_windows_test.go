package runner

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestWindowsApplicationDriveRelativeExtension(t *testing.T) {
	here := t.TempDir()
	drive := filepath.VolumeName(here)
	if len(drive) != 2 {
		t.Skip("requires a temporary directory on a drive letter")
	}
	t.Chdir(here)
	t.Setenv("PATHEXT", ".com;.exe")
	if err := os.WriteFile("probe.com", nil, 0600); err != nil {
		t.Fatal(err)
	}
	// Go probes for the extension relative to the runner's drive directory
	// before resolving the final path against the child's working directory.
	cmd := exec.Command(strings.ToLower(drive) + "probe")
	cmd.Dir = filepath.Join(here, "child")
	cmd.Env = []string{"PATHEXT=.exe"}
	got, err := windowsApplication(cmd)
	if want := filepath.Join(cmd.Dir, "probe.com"); err != nil || !strings.EqualFold(got, want) {
		t.Fatalf("got %q, %v, want %q", got, err, want)
	}

	cmd.Dir = `Z:\child`
	if strings.EqualFold(drive, "Z:") {
		cmd.Dir = `Y:\child`
	}
	got, err = windowsApplication(cmd)
	if want := filepath.Join(here, "probe.com"); err != nil || !strings.EqualFold(got, want) {
		t.Fatalf("got %q, %v, want %q", got, err, want)
	}
}

func TestWindowsApplicationUNCWorkingDirectory(t *testing.T) {
	t.Setenv("PATHEXT", "ExE")
	for _, dir := range []string{`\\server\share`, `\\?\C:\child`} {
		cmd := exec.Command(`.\probe.exe`)
		cmd.Dir = dir
		if got, err := windowsApplication(cmd); !errors.Is(err, syscall.EINVAL) {
			t.Errorf("relative path under %q: got %q, %v, want EINVAL", dir, got, err)
		}

		cmd = exec.Command(`C:\probe.exe`)
		cmd.Dir = dir
		if got, err := windowsApplication(cmd); err != nil || got != cmd.Path {
			t.Errorf("absolute path under %q: got %q, %v, want %q", dir, got, err, cmd.Path)
		}
	}
}
