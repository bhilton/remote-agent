package runner

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/internal/process"
	"golang.org/x/sys/windows"
)

// TestPublishedRecordsWithRenameHandle keeps delete access open as Windows
// does briefly during rename. The runner must not substitute its own clock.
func TestPublishedRecordsWithRenameHandle(t *testing.T) {
	dir := process.Dir(t.TempDir())
	at := time.Unix(123, 0).UTC()
	if err := dir.RequestStop(at); err != nil {
		t.Fatal(err)
	}
	if err := dir.WriteVerdict(process.Verdict{Time: at, Outcome: process.OutcomeInterrupted}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"control/stop.json", "verdict.json"} {
		name, err := windows.UTF16PtrFromString(filepath.Join(string(dir), path))
		if err != nil {
			t.Fatal(err)
		}
		h, err := windows.CreateFile(name, windows.DELETE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer windows.CloseHandle(h)
	}
	r := run{dir: dir}
	if got := r.stopRequestedAt(); !got.Equal(at) {
		t.Errorf("stop time %v, want %v", got, at)
	}
	if finished, err := dir.Finished(); err != nil || !finished {
		t.Errorf("Finished = %v, %v, want true, nil", finished, err)
	}
}
