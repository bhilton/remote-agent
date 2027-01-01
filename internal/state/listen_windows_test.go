package state

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestWriteFileHeldDestination checks that a blocked replacement preserves
// the published record and cleans up the staged file before returning.
func TestWriteFileHeldDestination(t *testing.T) {
	for name, write := range map[string]func(string, []byte) error{"atomic": WriteFileAtomic, "durable": WriteFileDurable} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "record.json")
			if err := os.WriteFile(path, []byte("old"), FileMode); err != nil {
				t.Fatal(err)
			}
			// An ordinary Windows reader denies delete sharing throughout the retry loop.
			held, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			err = write(path, []byte("new"))
			if closeErr := held.Close(); closeErr != nil {
				t.Fatal(closeErr)
			}
			var rename *os.LinkError
			if !errors.As(err, &rename) || rename.Op != "rename" || rename.New != path {
				t.Fatalf("write returned %v, want a failed rename to %s", err, path)
			}
			requireContents(t, path, "old")
			requireNoTemporaryFiles(t, path)
			if err := write(path, []byte("new")); err != nil {
				t.Fatal(err)
			}
			requireContents(t, path, "new")
			requireNoTemporaryFiles(t, path)
		})
	}
}
