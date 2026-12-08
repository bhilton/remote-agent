//go:build unix

package files

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// groupOf returns the group of the file at path.
func groupOf(t *testing.T, path string) int {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return int(info.Sys().(*syscall.Stat_t).Gid)
}

// otherGroup returns a group that this account may give a file and that a
// new file in dir does not get by itself. Without one there is nothing to
// tell a kept group from a new one, and the test is skipped.
func otherGroup(t *testing.T, dir string) int {
	t.Helper()
	probe := filepath.Join(dir, "probe")
	writeFile(t, probe, "")
	fresh := groupOf(t, probe)
	if err := os.Remove(probe); err != nil {
		t.Fatal(err)
	}
	groups, err := os.Getgroups()
	if err != nil {
		t.Fatal(err)
	}
	for _, group := range groups {
		if group != fresh {
			return group
		}
	}
	t.Skip("this account is in one group only, so a replaced file cannot show that it kept its group")
	return 0
}

// A replaced file keeps its group. Only the group is tested: an account
// that is not the administrator cannot give a file to another owner, and
// so cannot make a file whose kept owner would show. Keeping the owner,
// and leaving what may not be set, need the administrator to test.
func TestWriteKeepsTheGroupOfAReplacedFile(t *testing.T) {
	for _, through := range []string{"the path", "a link"} {
		t.Run(through, func(t *testing.T) {
			dir := t.TempDir()
			group := otherGroup(t, dir)
			target := filepath.Join(dir, "shared.conf")
			writeFile(t, target, "old")
			if err := os.Chown(target, -1, group); err != nil {
				t.Fatal(err)
			}
			path := target
			if through == "a link" {
				path = filepath.Join(dir, "link.conf")
				symlink(t, "shared.conf", path)
			}
			if _, err := Write(path, strings.NewReader("new"), WriteOptions{}); err != nil {
				t.Fatal(err)
			}
			requireContent(t, target, "new")
			if got := groupOf(t, target); got != group {
				t.Errorf("the replaced file has the group %d, want the %d of the file it replaced", got, group)
			}
		})
	}
}
