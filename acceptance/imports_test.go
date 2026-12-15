//go:build !acceptance_bundle

package acceptance

import (
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// modulePath is the module the suite belongs to.
const modulePath = "github.com/bhilton/remote-agent"

// The suite is black-box: it reaches the agent only through the client
// package and the documented files, never through the agent's own code.
func TestSuiteDoesNotImportInternalPackages(t *testing.T) {
	covers(t, "QA-1", "ADR 0015", "ADR 0021")
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	files := token.NewFileSet()
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
			continue
		}
		file, err := parser.ParseFile(files, entry.Name(), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		checked++
		for _, spec := range file.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			if isInternal(path) {
				t.Errorf("%s imports %q; the suite must not import internal packages", entry.Name(), path)
			}
		}
	}
	if checked == 0 {
		t.Error("found no Go files to check; is the test running in the suite's directory?")
	}
}

// isInternal reports whether path is an internal package of this module. The
// compiler already keeps other modules' internal packages out.
func isInternal(path string) bool {
	rest, inModule := strings.CutPrefix(path, modulePath+"/")
	return inModule && slices.Contains(strings.Split(rest, "/"), "internal")
}

func TestIsInternal(t *testing.T) {
	for path, want := range map[string]bool{
		modulePath + "/internal/config":     true,
		modulePath + "/internal":            true,
		modulePath + "/client/internal/x":   true,
		modulePath + "/client":              false,
		modulePath + "/internals":           false,
		"example.com/other/internal/config": false,
		"net/http/internal":                 false,
	} {
		if got := isInternal(path); got != want {
			t.Errorf("isInternal(%q) = %v, want %v", path, got, want)
		}
	}
}
