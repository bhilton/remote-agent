package main

import (
	"testing"

	"golang.org/x/sys/windows"
)

func canContainInstaller(*testing.T) bool { return true }

func watchInstaller(t *testing.T, pid int) func() bool {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { windows.CloseHandle(h) })
	return func() bool {
		status, err := windows.WaitForSingleObject(h, 0)
		if err != nil {
			t.Fatal(err)
		}
		return status == windows.WAIT_OBJECT_0
	}
}

func invalidTree(*testing.T) childTree { return childTree{} }
