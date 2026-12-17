package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestUntrackedFileBlocksBuild(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("only the bundle builder requires Git")
	}
	t.Chdir(t.TempDir())
	if err := exec.Command("git", "init", "-q").Run(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("extra.go", nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := cleanRevision(); err == nil || !strings.Contains(err.Error(), "extra.go") {
		t.Fatalf("expected dirty checkout naming extra.go, got %v", err)
	}
}

func TestArchiveFailureLeavesNoOutput(t *testing.T) {
	dir := t.TempDir()
	output := filepath.Join(dir, "suite.tar.gz")
	if err := writeArchive(output, dir, []string{"missing"}, "revision", "linux"); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("expected missing input, got %v", err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatalf("left files %v (%v)", files, err)
	}
}
