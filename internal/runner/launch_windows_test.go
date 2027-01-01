package runner

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// Closing the job cannot clean up a suspended command with keep.
func TestWindowsResumeFailureWithKeep(t *testing.T) {
	job, err := createJob(true)
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "ran")
	proc, err := createSuspended(standInCommand("touch:"+marker+";await:"+marker+".release"), job)
	if err != nil {
		windows.CloseHandle(job)
		t.Fatal(err)
	}
	self := windows.CurrentProcess()
	var pinned windows.Handle
	if err := windows.DuplicateHandle(self, proc.Process, self, &pinned, 0, false, windows.DUPLICATE_SAME_ACCESS); err != nil {
		discardSuspended(t, proc)
		windows.CloseHandle(job)
		t.Fatal(err)
	}
	defer discardSuspended(t, &windows.ProcessInformation{Process: pinned, Thread: proc.Thread})

	// Supply a valid thread handle without THREAD_SUSPEND_RESUME.
	var restricted windows.Handle
	if err := windows.DuplicateHandle(self, proc.Thread, self, &restricted, windows.SYNCHRONIZE, false, 0); err != nil {
		windows.CloseHandle(proc.Process)
		windows.CloseHandle(job)
		t.Fatal(err)
	}
	proc.Thread = restricted
	child, err := resumeCommand(proc, job)
	if child != nil {
		child.tree.kill()
		child.wait()
		child.tree.close()
		t.Fatal("started command without thread resume permission")
	}
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("expected denied resume, got %v", err)
	}
	if !processExited(pinned) {
		t.Error("command survived failed resume")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("expected no command marker, stat error %v", err)
	}
}

func TestWindowsEnvironmentBlock(t *testing.T) {
	cmd := &exec.Cmd{Env: []string{"a0=second", "A=old", "a=first", "SystemRoot=root"}}
	got := string(utf16.Decode(windowsEnvironment(cmd)))
	if want := "a=first\x00a0=second\x00SystemRoot=root\x00\x00"; got != want {
		t.Errorf("environment block %q, want %q", got, want)
	}
}

// A collection timeout may close the tree before the waiter even runs.
func TestWindowsWaitAfterTreeClose(t *testing.T) {
	child, err := startTree(standInCommand("exit:21"), true)
	if err != nil {
		t.Fatal(err)
	}
	child.tree.close()
	if result := child.wait(); result.err != nil || result.code != 21 || result.matchesForce {
		t.Fatalf("wait after tree close returned %+v, want ordinary exit 21", result)
	}
}
