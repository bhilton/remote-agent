//go:build unix && !acceptance_bundle

package acceptance

import (
	"os"
	"sync"
	"testing"
)

func blockRead(t *testing.T, path string) func() {
	if err := os.Chmod(path, 0200); err != nil {
		t.Fatal(err)
	}
	return sync.OnceFunc(func() {
		if err := os.Chmod(path, 0600); err != nil {
			t.Error(err)
		}
	})
}
