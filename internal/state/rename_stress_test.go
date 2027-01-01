//go:build rename_stress

package state

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// TestWriteFileFromSeveralGoroutines diagnoses contention by reporting every
// failed replacement. Callers normally coordinate conflicting writes (ADR 0058).
func TestWriteFileFromSeveralGoroutines(t *testing.T) {
	writers := map[string]func(string, []byte) error{"atomic": WriteFileAtomic, "durable": WriteFileDurable}
	for name, write := range writers {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "record.json")
			const goroutines, rounds = 8, 25
			// Contents of different lengths, so that one written over
			// another would show.
			content := func(g int) string { return strings.Repeat(fmt.Sprintf("writer %d;", g), 50*(g+1)) }
			var group sync.WaitGroup
			failed := make(chan error, goroutines*rounds)
			for g := range goroutines {
				group.Go(func() {
					for range rounds {
						if err := write(path, []byte(content(g))); err != nil {
							failed <- err
						}
					}
				})
			}
			group.Wait()
			close(failed)
			for err := range failed {
				t.Errorf("a write failed: %v", err)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			whole := false
			for g := range goroutines {
				whole = whole || string(got) == content(g)
			}
			if !whole {
				t.Errorf("the file holds %d bytes that are not the content of one writer: %.60q...", len(got), got)
			}
			requireNoTemporaryFiles(t, path)
		})
	}
}
