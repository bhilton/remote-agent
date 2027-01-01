package runner

import (
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// A runner can die before it publishes a PID. Closing its only job handle
// at the first suspended boundary must have the requested effect already.
func TestWindowsJobAtCreation(t *testing.T) {
	for _, policy := range []string{"stop", "keep"} {
		t.Run(policy, func(t *testing.T) {
			keep := policy == "keep"
			job, err := createJob(keep)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if job != 0 {
					windows.CloseHandle(job)
				}
			}()
			marker := filepath.Join(t.TempDir(), "ran")
			cmd := standInCommand("touch:" + marker + ";await:" + marker + ".release")
			proc, err := createSuspended(cmd, job)
			if err != nil {
				t.Fatal(err)
			}
			defer discardSuspended(t, proc)
			// A check for membership in any job can match the CI host.
			var member int32
			check := kernel32.NewProc("IsProcessInJob")
			if ok, _, err := check.Call(uintptr(proc.Process), uintptr(job), uintptr(unsafe.Pointer(&member))); ok == 0 {
				t.Fatal(err)
			}
			if member == 0 {
				t.Error("suspended command outside its job at creation")
			}
			if processExited(proc.Process) {
				t.Fatal("command exited before job closure")
			}
			if err := windows.CloseHandle(job); err != nil {
				t.Fatal(err)
			}
			job = 0
			timeout, want := uint32(10000), uint32(windows.WAIT_OBJECT_0)
			if keep {
				timeout, want = 250, uint32(windows.WAIT_TIMEOUT)
			}
			if event, err := windows.WaitForSingleObject(proc.Process, timeout); err != nil || event != want {
				t.Errorf("after job close: event %d, error %v, want %d", event, err, want)
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Fatalf("expected no command marker, stat error %v", err)
			}
		})
	}
}

func TestWindowsInvalidJobRejectsCreation(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "ran")
	proc, err := createSuspended(standInCommand("touch:"+marker), 0)
	if proc != nil {
		defer discardSuspended(t, proc)
	}
	if err == nil || proc != nil {
		t.Fatalf("invalid job returned process %v, error %v", proc, err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("expected no command marker, stat error %v", err)
	}
}

// A kept or unassigned command stays suspended until the test cleans it up.
func discardSuspended(t *testing.T, proc *windows.ProcessInformation) {
	t.Helper()
	defer windows.CloseHandle(proc.Process)
	windows.CloseHandle(proc.Thread)
	if processExited(proc.Process) {
		return
	}
	if err := windows.TerminateProcess(proc.Process, 1); err != nil {
		t.Error(err)
	}
	if event, err := windows.WaitForSingleObject(proc.Process, 10000); err != nil || event != windows.WAIT_OBJECT_0 {
		t.Errorf("waiting for teardown: event %d, error %v", event, err)
	}
}
