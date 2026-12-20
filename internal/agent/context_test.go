package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAbsoluteDirectory(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if got := absoluteDirectory(""); got != "" {
		t.Errorf("empty directory became %q", got)
	}
	if got, want := absoluteDirectory("state"), filepath.Join(cwd, "state"); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
