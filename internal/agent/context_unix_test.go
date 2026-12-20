//go:build unix

package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAbsoluteDirectoryThroughSymlink(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.MkdirAll("target/subdir", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target/subdir", "link"); err != nil {
		t.Fatal(err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.Stat("target")
	if err != nil {
		t.Fatal(err)
	}
	check := func(dir string) {
		t.Helper()
		path := absoluteDirectory(dir)
		got, err := os.Stat(filepath.Clean(path))
		if err != nil {
			t.Fatal(err)
		}
		if !filepath.IsAbs(path) || !os.SameFile(got, want) {
			t.Errorf("absoluteDirectory(%q) = %q, want an absolute path to target", dir, path)
		}
	}
	check("link/../")
	check(cwd + "/link/../")
	if got := absoluteDirectory("missing/../"); got != "" {
		t.Errorf("unresolved directory became %q", got)
	}
	if got := absoluteDirectory("missing/"); got != filepath.Join(cwd, "missing") {
		t.Errorf("missing directory became %q", got)
	}
	t.Chdir("target")
	t.Setenv("PWD", cwd+"/link/..")
	check(".")
	t.Chdir("../link")
	t.Setenv("PWD", cwd+"/link")
	check("..")
}
