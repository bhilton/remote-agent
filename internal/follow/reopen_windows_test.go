package follow

import (
	"os"

	"github.com/bhilton/remote-agent/internal/files"
	"golang.org/x/sys/windows"
)

// Opening still succeeds, but the first byte of the saved trail cannot
// be read. The follower must not treat this as a checksum mismatch.
func (d *logDir) blockResume(name string) func() {
	d.t.Helper()
	file, err := os.OpenFile(d.path(name), os.O_RDWR, 0)
	if err != nil {
		d.t.Fatal(err)
	}
	d.t.Cleanup(func() { file.Close() })
	handle := windows.Handle(file.Fd())
	var offset windows.Overlapped
	if err := windows.LockFileEx(handle, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &offset); err != nil {
		d.t.Fatal(err)
	}
	reader, err := files.Open(d.path(name))
	if err != nil {
		d.t.Fatal(err)
	}
	defer reader.Close()
	if _, err := reader.ReadAt(make([]byte, 1), 0); err == nil {
		d.t.Fatal("read through the byte-range lock succeeded")
	}
	return func() {
		if err := windows.UnlockFileEx(handle, 0, 1, 0, &offset); err != nil {
			d.t.Fatal(err)
		}
		// The open handle also prevents a rename after the lock is gone.
		if err := file.Close(); err != nil {
			d.t.Fatal(err)
		}
	}
}
