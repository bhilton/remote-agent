package files

import "golang.org/x/sys/unix"

func probeStep(parent, name string) error {
	const flags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
	dir, err := unix.Open(parent, flags, 0)
	if err != nil {
		return err
	}
	defer unix.Close(dir)
	child, err := unix.Openat(dir, name, flags, 0)
	if err != nil {
		return err
	}
	defer unix.Close(child)

	// This observes a changed filesystem after open, before reading entries.
	// Equal IDs cannot rule out redirects within one filesystem.
	var from, to unix.Statfs_t
	if err := unix.Fstatfs(dir, &from); err != nil {
		return err
	}
	if err := unix.Fstatfs(child, &to); err != nil {
		return err
	}
	if from.Fsid != to.Fsid {
		return unix.EXDEV
	}
	return nil
}
