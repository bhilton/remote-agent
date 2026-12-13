package server

import (
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsFullDisk(t *testing.T) {
	checkWriteFailure(t, windows.ERROR_DISK_FULL, "disk_full")
	checkWriteFailure(t, windows.ERROR_HANDLE_DISK_FULL, "disk_full")
}
