//go:build unix

package acceptance

import (
	"os"
	"testing"
)

func denyLogReads(t *testing.T, path string) func() {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("requires an ordinary account for read denial")
	}
	if err := os.Chmod(path, 0200); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := os.Chmod(path, 0600); err != nil {
			t.Fatal(err)
		}
	}
}
