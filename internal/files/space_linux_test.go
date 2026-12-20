package files

import (
	"testing"

	"golang.org/x/sys/unix"
)

func TestSpaceBlockSize(t *testing.T) {
	stat := unix.Statfs_t{Bsize: 4096, Frsize: 512}
	if got := spaceBlockSize(&stat); got != 512 {
		t.Errorf("block size = %d, want 512", got)
	}
	stat.Frsize = 0
	if got := spaceBlockSize(&stat); got != 4096 {
		t.Errorf("fallback block size = %d, want 4096", got)
	}
}
