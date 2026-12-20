package acceptance

import (
	"testing"

	"golang.org/x/sys/unix"
)

func localSpace(t *testing.T, dir string) (total, available uint64) {
	t.Helper()
	var stat unix.Statfs_t
	if err := unix.Statfs(dir, &stat); err != nil {
		t.Fatal(err)
	}
	size := uint64(stat.Bsize)
	return stat.Blocks * size, stat.Bavail * size
}
