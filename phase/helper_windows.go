package main

import (
	"errors"
	"os"
	"os/exec"
	"unsafe"

	"golang.org/x/sys/windows"
)

func spawnHelper(cmd *exec.Cmd) error {
	// This nested job intentionally has no kill-on-close. The tool exits
	// before the phase, leaving cleanup to the outer supervisor.
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(job)
	if err := windows.AssignProcessToJobObject(job, windows.CurrentProcess()); err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	defer cmd.Process.Release()
	child, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION, false, uint32(cmd.Process.Pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(child)

	// A null job would also match a hosting service's enclosing job.
	check := windows.NewLazySystemDLL("kernel32.dll").NewProc("IsProcessInJob")
	var member int32
	ok, _, err := check.Call(uintptr(child), uintptr(job), uintptr(unsafe.Pointer(&member)))
	if ok == 0 {
		return err
	}
	if member == 0 {
		return errors.New("helper missing from tool job")
	}
	return os.WriteFile("nested", []byte("ok"), 0600)
}
