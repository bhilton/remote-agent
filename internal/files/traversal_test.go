package files

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// M7.19 probes only the decision to enter a directory. Never pass a real
// volume root to a removal routine, even in a negative test.
func TestTraversalRoots(t *testing.T) {
	roots := []string{"/", "/workspace/.."}
	if runtime.GOOS == "windows" {
		roots = []string{`C:\`, `C:\workspace\..`, `\\server\share`, `\\server\share\`, `\\server\share\work\..`,
			`\\?\C:\`, `\\?\UNC\server\share\`, `\\?\Volume{00000000-0000-0000-0000-000000000000}\`}
	}
	for _, path := range roots {
		clean, err := CleanPath(path)
		if err == nil && !isRoot(clean) {
			t.Errorf("%q accepted as non-root %q", path, clean)
		}
	}
}

func traversalFixture(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	for _, dir := range []string{"work", "outside"} {
		if err := os.MkdirAll(filepath.Join(base, dir, "nested"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	marker := filepath.Join(base, "outside", "nested", "sentinel")
	writeFile(t, marker, "keep")
	t.Cleanup(func() { requireContent(t, marker, "keep") })
	return base
}

// A safe-looking final name can be reached through an intermediate link.
// The first rejected component must stop the walk before that lookup.
func TestTraversalLinks(t *testing.T) {
	base := traversalFixture(t)
	work := filepath.Join(base, "work")
	outside := filepath.Join(base, "outside")

	if _, err := probePath(base, "work/nested"); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(work, "file"), "data")
	if err := probeStep(work, "file"); err == nil {
		t.Fatal("regular file allowed descent")
	}
	if err := probeStep(work, "absent"); err == nil {
		t.Fatal("unresolved component allowed descent")
	}
	t.Run("symlink", func(t *testing.T) {
		symlink(t, outside, filepath.Join(base, "linked-root"))
		symlink(t, outside, filepath.Join(work, "child"))
		symlink(t, filepath.Join(base, "absent"), filepath.Join(work, "dangling"))
		for _, tc := range []struct{ path, stop string }{
			{"linked-root", "linked-root"},
			{"linked-root/nested", "linked-root"},
			{"work/child", "child"},
			{"work/dangling", "dangling"},
		} {
			if stopped, err := probePath(base, tc.path); err == nil || stopped != tc.stop {
				t.Errorf("%s stopped at %q (%v), want %q", tc.path, stopped, err, tc.stop)
			}
		}
		for _, child := range []string{"child", "dangling"} {
			link := filepath.Join(work, child)
			requireLink(t, link)
			if err := os.Remove(link); err != nil {
				t.Fatal(err)
			}
		}
		requireLink(t, filepath.Join(base, "linked-root"))
	})
}

// probePath walks fixed relative fixture names under a stable, trusted
// parent. It does not protect against replacement between observations.
func probePath(parent, path string) (string, error) {
	for name := range strings.SplitSeq(path, "/") {
		if err := probeStep(parent, name); err != nil {
			return name, err
		}
		parent = filepath.Join(parent, name)
	}
	return "", nil
}
