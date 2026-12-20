//go:build unix

package files

import (
	"errors"
	"math"

	"golang.org/x/sys/unix"
)

func filesystemSpace(path string) (total, available uint64, err error) {
	var stat unix.Statfs_t
	if err := unix.Statfs(path, &stat); err != nil {
		return 0, 0, err
	}
	return spaceFromStat(&stat)
}

func spaceFromStat(stat *unix.Statfs_t) (total, available uint64, err error) {
	unit := spaceBlockSize(stat)
	if unit <= 0 {
		return 0, 0, errors.New("invalid filesystem block size")
	}
	size := uint64(unit)
	// Bfree includes reserved blocks the agent may not be able to use.
	if max(stat.Blocks, stat.Bavail) > math.MaxUint64/size {
		return 0, 0, errors.New("filesystem byte count overflows uint64")
	}
	return stat.Blocks * size, stat.Bavail * size, nil
}
