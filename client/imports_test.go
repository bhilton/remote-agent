package client

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The shared credential reader is the only local import allowed to the
// client (ADR 0021). Check test files too, since they can add dependencies.
func TestClientImports(t *testing.T) {
	checkImports(t, ".", "github.com/bhilton/remote-agent/internal/tlsfiles")
	checkImports(t, "../internal/tlsfiles", "")
}

func checkImports(t *testing.T, dir, allowed string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	files := token.NewFileSet()
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
			continue
		}
		name := filepath.Join(dir, entry.Name())
		file, err := parser.ParseFile(files, name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, spec := range file.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			if path == allowed {
				continue
			}
			// A standard library path has no dot in its first element;
			// every module path starts with a host name.
			if first, _, _ := strings.Cut(path, "/"); strings.Contains(first, ".") || path == "C" {
				t.Errorf("%s imports %q, which is not in the standard library", name, path)
			}
		}
	}
}
