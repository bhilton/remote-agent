package files

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func probeStep(parent, name string) error {
	const flags = unix.O_PATH | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
	dir, err := unix.Open(parent, flags, 0)
	if err != nil {
		return err
	}
	defer unix.Close(dir)

	// Checking the device alone misses bind mounts of a sibling directory.
	child, err := unix.Openat2(dir, name, &unix.OpenHow{
		Flags:   flags,
		Resolve: unix.RESOLVE_NO_XDEV | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_BENEATH,
	})
	if err != nil {
		return err
	}
	return unix.Close(child)
}

// TestTraversalMounts observes a disposable fixture mounted by the caller.
// Nothing here creates, removes or unmounts anything under the supplied path.
func TestTraversalMounts(t *testing.T) {
	base := os.Getenv("M719_MOUNT_FIXTURE")
	if base == "" {
		t.Skip("set M719_MOUNT_FIXTURE to the prepared mount fixture")
	}
	if !filepath.IsAbs(base) {
		t.Fatal("M719_MOUNT_FIXTURE must be absolute")
	}
	work := filepath.Join(base, "work")
	outside := filepath.Join(base, "outside")
	t.Cleanup(func() { requireContent(t, filepath.Join(outside, "sentinel"), "keep") })

	parent := mountStat(t, work)
	source := mountStat(t, outside)
	for _, name := range []string{"bind", "tmpfs"} {
		child := mountStat(t, filepath.Join(work, name))
		sameDevice := child.Dev_major == parent.Dev_major && child.Dev_minor == parent.Dev_minor
		if child.Mnt_id == parent.Mnt_id || sameDevice != (name == "bind") {
			t.Fatalf("unexpected mount or device for %s", name)
		}
		if name == "bind" && (child.Ino != source.Ino || child.Dev_major != source.Dev_major || child.Dev_minor != source.Dev_minor) {
			t.Fatal("bind does not identify outside")
		}
		err := probeStep(work, name)
		t.Logf("%s descent: %v", name, err)
		if err != unix.EXDEV {
			t.Errorf("%s: got %v, want EXDEV", name, err)
		}
	}
}

func mountStat(t *testing.T, path string) unix.Statx_t {
	t.Helper()
	var st unix.Statx_t
	const mask = unix.STATX_MNT_ID | unix.STATX_INO | unix.STATX_TYPE
	if err := unix.Statx(unix.AT_FDCWD, path, unix.AT_SYMLINK_NOFOLLOW, mask, &st); err != nil {
		t.Fatal(err)
	}
	if st.Mask&mask != mask || st.Mode&unix.S_IFMT != unix.S_IFDIR {
		t.Fatalf("%s: incomplete metadata or not a directory", path)
	}
	t.Logf("%s mount=%d device=%d:%d inode=%d", filepath.Base(path), st.Mnt_id, st.Dev_major, st.Dev_minor, st.Ino)
	return st
}
