//go:build unix

package files

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestWriteLongRelativeLinkChain(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "link")
	// Each target fits separately, but concatenating both would exceed PathMax.
	prefix := strings.Repeat("./", unix.PathMax/4)
	symlink(t, prefix+"middle", link)
	symlink(t, prefix+uploadExample("0"), filepath.Join(dir, "middle"))
	if _, err := os.Stat(link); !os.IsNotExist(err) {
		t.Fatalf("not dangling: %v", err)
	}
	written, err := Write(link, strings.NewReader("complete"), WriteOptions{})
	if err != nil || !written.Created {
		t.Fatalf("replacement: created=%t err=%v", written.Created, err)
	}
	requireRegular(t, link)
	requireContent(t, link, "complete")
}
