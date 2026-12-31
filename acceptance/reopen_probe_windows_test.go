//go:build !acceptance_bundle

package acceptance

import (
	"golang.org/x/sys/windows"
	"sync"
	"testing"
)

func blockRead(t *testing.T, path string) func() {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE, windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	return sync.OnceFunc(func() {
		if err := windows.CloseHandle(h); err != nil {
			t.Error(err)
		}
	})
}
