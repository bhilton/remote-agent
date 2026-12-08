//go:build unix

package runner

import (
	"os"
	"path/filepath"
	"testing"
)

// makeProgram creates a program in dir that the name finds, and returns its
// path.
func makeProgram(t *testing.T, dir, name string) string {
	t.Helper()
	file := filepath.Join(dir, name)
	if err := os.WriteFile(file, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return file
}

// The lookup follows exec.LookPath on Unix, so that a request that sets PATH
// finds what the same name would find with that PATH in the runner's own
// environment. Each case guards one of its rules.
func TestFindProgramOnUnix(t *testing.T) {
	t.Run("the first entry that has the program", func(t *testing.T) {
		first, second, third := t.TempDir(), t.TempDir(), t.TempDir()
		want := makeProgram(t, second, "tool")
		makeProgram(t, third, "tool")
		requireFound(t, "tool", []string{"PATH=" + pathOf(first, second, third)}, want)
	})
	t.Run("the last PATH in the environment", func(t *testing.T) {
		earlier, later := t.TempDir(), t.TempDir()
		makeProgram(t, earlier, "tool")
		want := makeProgram(t, later, "tool")
		requireFound(t, "tool", []string{"PATH=" + earlier, "PATH=" + later}, want)
	})
	t.Run("a directory is not a match", func(t *testing.T) {
		first, second := t.TempDir(), t.TempDir()
		if err := os.Mkdir(filepath.Join(first, "tool"), 0o755); err != nil {
			t.Fatal(err)
		}
		want := makeProgram(t, second, "tool")
		requireFound(t, "tool", []string{"PATH=" + pathOf(first, second)}, want)
	})
	t.Run("a file that may not be run is not a match", func(t *testing.T) {
		first, second := t.TempDir(), t.TempDir()
		if err := os.WriteFile(filepath.Join(first, "tool"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		want := makeProgram(t, second, "tool")
		requireFound(t, "tool", []string{"PATH=" + pathOf(first, second)}, want)
	})
	t.Run("not in any entry", func(t *testing.T) {
		requireNotFound(t, "tool", []string{"PATH=" + pathOf(t.TempDir(), t.TempDir())})
	})
	t.Run("an empty PATH has no entries", func(t *testing.T) {
		t.Chdir(t.TempDir())
		makeProgram(t, ".", "tool")
		requireNotFound(t, "tool", []string{"PATH="})
	})
	t.Run("names that are never looked up", func(t *testing.T) {
		dir := t.TempDir()
		for _, name := range []string{"", ".", ".."} {
			requireNotFound(t, name, []string{"PATH=" + dir})
		}
	})
	// An empty entry is the current directory, as in a shell. A match
	// there is relative, so it is refused rather than not found.
	t.Run("an empty entry is the current directory, and refused", func(t *testing.T) {
		t.Chdir(t.TempDir())
		makeProgram(t, ".", "tool")
		found, err := findProgram("tool", []string{"PATH=" + pathOf("", t.TempDir())})
		requireRelativeEntryRefused(t, found, err)
	})
	t.Run("a relative entry is refused", func(t *testing.T) {
		t.Chdir(t.TempDir())
		if err := os.Mkdir("bin", 0o755); err != nil {
			t.Fatal(err)
		}
		makeProgram(t, "bin", "tool")
		found, err := findProgram("tool", []string{"PATH=bin"})
		requireRelativeEntryRefused(t, found, err)
	})
}
