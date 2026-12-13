//go:build unix

package acceptance

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/bhilton/remote-agent/client"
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
// tell a kept group from a new one, and the case is skipped.
func otherGroup(t *testing.T, dir string) int {
	t.Helper()
	probe := filepath.Join(dir, "probe")
	writeLocal(t, probe, "")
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

// A file that an upload replaces keeps its owner and group, as it keeps its
// permission bits. Without that, a file that an agent running as the
// administrator replaces would become the administrator's.
//
// The case shows it with the group: an account that is not the
// administrator cannot give a file to another owner, so only a group it is
// a member of can differ from what a new file gets.
func TestUploadKeepsTheGroupOfAReplacedFile(t *testing.T) {
	covers(t, "FILE-1", "ADR 0032")
	t.Parallel()
	agent := startAgent(t)
	dir := t.TempDir()
	group := otherGroup(t, dir)
	path := filepath.Join(dir, "shared.conf")
	writeLocal(t, path, "old")
	if err := os.Chown(path, -1, group); err != nil {
		t.Fatal(err)
	}

	if _, created := upload(t, agent, path, "new", client.WriteFileOptions{}); created {
		t.Error("the agent says the file is new")
	}
	requireLocal(t, path, "new")
	if got := groupOf(t, path); got != group {
		t.Errorf("the replaced file has the group %d, want the %d of the file it replaced", got, group)
	}
}

// An upload to a symbolic link keeps the group of the file that the link
// led to, as it keeps its permission bits: that file is the one the upload
// replaces. The file itself keeps its group and its content.
func TestUploadToALinkKeepsTheGroupOfTheFileItLedTo(t *testing.T) {
	covers(t, "FILE-1", "ADR 0032")
	t.Parallel()
	agent := startAgent(t)
	_, etc, target, link := linkedFile(t)
	group := otherGroup(t, etc)
	if err := os.Chown(target, -1, group); err != nil {
		t.Fatal(err)
	}

	if _, created := upload(t, agent, link, "new", client.WriteFileOptions{}); created {
		t.Error("the agent says the file is new, although the link led to a file")
	}
	requireFileOfItsOwn(t, link, "new")
	if got := groupOf(t, link); got != group {
		t.Errorf("the new file has the group %d, want the %d of the file that the link led to", got, group)
	}
	requireLocal(t, target, "old")
	if got := groupOf(t, target); got != group {
		t.Errorf("the file that the link led to has the group %d after the upload, want the %d it had", got, group)
	}
}
