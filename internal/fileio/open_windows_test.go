package fileio

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadFileLongStatePath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), strings.Repeat("records\\", 34))
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "request.json")
	if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := ReadFile(path)
	if err != nil || string(got) != "{}" {
		t.Fatalf("ReadFile = %q, %v, want {}, nil", got, err)
	}
}
