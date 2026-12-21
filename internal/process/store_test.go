package process

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// The IDs of a store are the names of its directories that have the form of
// an ID, sorted, whether or not their records can be read. Staging and
// removal directories, files and unrelated names are not among them.
func TestStoreIDs(t *testing.T) {
	root := filepath.Join(t.TempDir(), "processes")
	store := NewStore(root)
	if ids, err := store.IDs(); err != nil || len(ids) != 0 || ids == nil {
		t.Fatalf("a store that does not exist yet has the IDs %#v (%v), want an empty list", ids, err)
	}

	var generator IDs
	now := time.Date(2026, 12, 7, 10, 15, 0, 0, time.UTC)
	request := &Request{Argv: []string{"prog"}}
	if err := request.Normalize(); err != nil {
		t.Fatal(err)
	}
	complete := generator.Next(now)
	if _, err := store.Create(complete, request, now, ""); err != nil {
		t.Fatal(err)
	}
	missing := generator.Next(now)
	staged := generator.Next(now) + creatingMark
	removing := generator.Next(now)
	file := generator.Next(now)
	for _, dir := range []string{missing, staged, removing + removingMark, "not-an-id"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, file), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	ids, err := store.IDs()
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{complete, missing}; !slices.Equal(ids, want) {
		t.Errorf("the store has the IDs %v, want %v", ids, want)
	}
}
