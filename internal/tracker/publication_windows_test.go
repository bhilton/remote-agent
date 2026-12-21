package tracker

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bhilton/remote-agent/internal/process"
)

// A lingering Windows handle can keep an abandoned preparation on disk.
// It must not prevent startup or appear as a published process.
func TestAbandonedCreationHeldOpen(t *testing.T) {
	root := storeRoot(t)
	staged := filepath.Join(root, leftID+".creating")
	if err := os.MkdirAll(staged, 0700); err != nil {
		t.Fatal(err)
	}
	// os.Create deliberately omits delete sharing.
	held, err := os.Create(filepath.Join(staged, "request.json"))
	if err != nil {
		t.Fatal(err)
	}
	f := fixtureAt(t, root, "")
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.log.String(), leftID+".creating") {
		t.Errorf("missing cleanup warning: %s", f.log)
	}
	if _, err := f.Get(leftID); !errors.Is(err, process.ErrNotFound) {
		t.Errorf("unpublished process lookup: %v", err)
	}
	fixtureAt(t, root, "")
	if _, err := os.Stat(staged); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("abandoned directory after another restart: %v", err)
	}
}
