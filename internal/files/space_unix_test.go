//go:build unix

package files

import (
	"math"
	"testing"

	"golang.org/x/sys/unix"
)

func TestSpaceFromStat(t *testing.T) {
	for _, available := range []uint64{0, 3} {
		stat := unix.Statfs_t{Blocks: 12, Bfree: 5, Bavail: available, Bsize: 4096}
		total, got, err := spaceFromStat(&stat)
		if err != nil || total != 12*4096 || got != available*4096 {
			t.Errorf("Bavail %d: got %d total, %d available, error %v", available, total, got, err)
		}
	}
}

func TestInvalidSpace(t *testing.T) {
	for _, stat := range []unix.Statfs_t{
		{Bsize: 0},
		{Bsize: 2, Blocks: math.MaxUint64},
		{Bsize: 2, Bavail: math.MaxUint64},
	} {
		if _, _, err := spaceFromStat(&stat); err == nil {
			t.Errorf("accepted block size %d, blocks %d, available %d", stat.Bsize, stat.Blocks, stat.Bavail)
		}
	}
}
