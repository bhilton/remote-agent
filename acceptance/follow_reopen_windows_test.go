package acceptance

import (
	"sync"
	"testing"

	"golang.org/x/sys/windows"
)

func denyLogReads(t *testing.T, path string) func() {
	t.Helper()
	// Allow writes and rotation while refusing new readers.
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE, windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	restore := sync.OnceFunc(func() {
		if err := windows.CloseHandle(h); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(restore)
	return restore
}
