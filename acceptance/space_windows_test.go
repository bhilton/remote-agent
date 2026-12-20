package acceptance

import (
	"testing"

	"golang.org/x/sys/windows"
)

func localSpace(t *testing.T, dir string) (total, available uint64) {
	t.Helper()
	path, err := windows.UTF16PtrFromString(dir + `\`)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.GetDiskFreeSpaceEx(path, &available, &total, nil); err != nil {
		t.Fatal(err)
	}
	return total, available
}
