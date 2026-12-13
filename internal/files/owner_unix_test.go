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

// ownerOf returns the owner of the file at path.
func ownerOf(t *testing.T, path string) int {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return int(info.Sys().(*syscall.Stat_t).Uid)
}

// An account in several groups can test group preservation without
// needing permission to change the owner.
func TestWriteKeepsTheGroupOfAReplacedFile(t *testing.T) {
	dir := t.TempDir()
	group := otherGroup(t, dir)
	path := filepath.Join(dir, "shared.conf")
	writeFile(t, path, "old")
	if err := os.Chown(path, -1, group); err != nil {
		t.Fatal(err)
	}
	if _, err := Write(path, strings.NewReader("new"), WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	requireContent(t, path, "new")
	if got := groupOf(t, path); got != group {
		t.Errorf("the replaced file has the group %d, want the %d of the file it replaced", got, group)
	}
}

// An upload to a link gives the new file the group of the file the link
// led to, as for any replaced file (ADR 0032), and leaves that file alone.
func TestWriteOverALinkKeepsTheGroupOfTheFileItLedTo(t *testing.T) {
	_, etc, target := linkedFile(t, "old")
	group := otherGroup(t, etc)
	if err := os.Chown(target, -1, group); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(etc, "app.conf")
	symlink(t, target, link)
	if _, err := Write(link, strings.NewReader("new"), WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	requireRegular(t, link)
	requireContent(t, target, "old")
	if got := groupOf(t, link); got != group {
		t.Errorf("the new file has the group %d, want the %d of the file the link led to", got, group)
	}
}

// An upload to a link gives the new file the owner of the file the link
// led to. Only the administrator may give a file another owner, so only it
// can make a file whose kept owner would show.
func TestWriteOverALinkKeepsTheOwnerOfTheFileItLedTo(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("only the administrator may give a file another owner")
	}
	_, etc, target := linkedFile(t, "old")
	// Any owner other than the administrator shows that it was kept; 65534
	// is "nobody" on the systems that have one, and an owner need not exist.
	const owner = 65534
	if err := os.Chown(target, owner, -1); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(etc, "app.conf")
	symlink(t, target, link)
	if _, err := Write(link, strings.NewReader("new"), WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	requireRegular(t, link)
	if got := ownerOf(t, link); got != owner {
		t.Errorf("the new file has the owner %d, want the %d of the file the link led to", got, owner)
	}
}
