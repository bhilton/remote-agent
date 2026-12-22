package cgroup

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSignalsUseOpenGroup(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "command")
	create := func(pid string) {
		t.Helper()
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		for name, value := range map[string]string{"cgroup.kill": "0", "cgroup.procs": pid} {
			if err := os.WriteFile(filepath.Join(path, name), []byte(value), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	create("12")
	group, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer group.Close()
	old := filepath.Join(root, "old")
	if err := os.Rename(path, old); err != nil {
		t.Fatal(err)
	}
	create("13")
	members, err := Members(group)
	if err != nil || len(members) != 1 || !members[12] {
		t.Fatalf("members: %v, %v", members, err)
	}
	if err := Kill(group); err != nil {
		t.Fatal(err)
	}
	for dir, want := range map[string]string{path: "0", old: "1"} {
		b, err := os.ReadFile(filepath.Join(dir, "cgroup.kill"))
		if err != nil || string(b) != want {
			t.Errorf("kill in %s: %q, %v", dir, b, err)
		}
	}
}

func TestCgroupPath(t *testing.T) {
	for data, want := range map[string]string{
		"0::/\n":                    mount,
		"1:cpu:/other\n0::/a/b:c\n": mount + "/a/b:c",
		"1:cpu:/only\n":             "",
		"0::relative":               "",
		"0::/../host":               "",
		"0::/a/../b":                "",
		"0:://b":                    "",
		"0::/.":                     "",
		"0::/a/./b":                 "",
	} {
		got, err := unifiedPath(data)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("%q: got %q, %v, want %q", data, got, err, want)
		}
	}
}
