package files

import "golang.org/x/sys/unix"

// Linux reports counts in fragment units when the filesystem supplies them.
func spaceBlockSize(stat *unix.Statfs_t) int64 {
	if stat.Frsize > 0 {
		return stat.Frsize
	}
	return stat.Bsize
}
