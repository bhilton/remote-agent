//go:build windows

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
	return makeFile(t, dir, name+".exe")
}

// makeFile creates an empty file in dir and returns its path. Windows tells
// a program by its extension, so the content does not matter to the lookup.
func makeFile(t *testing.T, dir, file string) string {
	t.Helper()
	path := filepath.Join(dir, file)
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// The lookup follows exec.LookPath on Windows, so that a request that sets
// PATH or PATHEXT finds what the same name would find with them in the
// runner's own environment. Each case guards one of its rules.
func TestFindProgramOnWindows(t *testing.T) {
	t.Run("the first entry that has the program", func(t *testing.T) {
		first, second, third := t.TempDir(), t.TempDir(), t.TempDir()
		want := makeProgram(t, second, "tool")
		makeProgram(t, third, "tool")
		requireFound(t, "tool", []string{"PATH=" + pathOf(first, second, third)}, want)
	})
	t.Run("the default extensions without PATHEXT", func(t *testing.T) {
		dir := t.TempDir()
		want := makeFile(t, dir, "tool.cmd")
		requireFound(t, "tool", []string{"PATH=" + dir}, want)
	})
	t.Run("the extensions in the order of PATHEXT", func(t *testing.T) {
		dir := t.TempDir()
		makeFile(t, dir, "tool.exe")
		want := makeFile(t, dir, "tool.run")
		requireFound(t, "tool", []string{"PATH=" + dir, "PATHEXT=.RUN;.EXE"}, want)
	})
	t.Run("an extension without its dot", func(t *testing.T) {
		dir := t.TempDir()
		want := makeFile(t, dir, "tool.run")
		requireFound(t, "tool", []string{"PATH=" + dir, "PATHEXT=RUN"}, want)
	})
	t.Run("only the extensions of PATHEXT", func(t *testing.T) {
		dir := t.TempDir()
		makeFile(t, dir, "tool.exe")
		requireNotFound(t, "tool", []string{"PATH=" + dir, "PATHEXT=.RUN"})
	})
	t.Run("a PATHEXT with no extensions tries the name alone", func(t *testing.T) {
		dir := t.TempDir()
		want := makeFile(t, dir, "tool")
		requireFound(t, "tool", []string{"PATH=" + dir, "PATHEXT=;"}, want)
	})
	t.Run("the names of the variables in any case", func(t *testing.T) {
		dir := t.TempDir()
		want := makeFile(t, dir, "tool.run")
		requireFound(t, "tool", []string{"path=" + dir, "PathExt=.run"}, want)
	})
	t.Run("the last of the names that differ in case", func(t *testing.T) {
		earlier, later := t.TempDir(), t.TempDir()
		makeProgram(t, earlier, "tool")
		want := makeProgram(t, later, "tool")
		requireFound(t, "tool", []string{"PATH=" + earlier, "Path=" + later}, want)
	})
	t.Run("a name with an extension as it is", func(t *testing.T) {
		dir := t.TempDir()
		makeFile(t, dir, "tool.bat.exe")
		want := makeFile(t, dir, "tool.bat")
		requireFound(t, "tool.bat", []string{"PATH=" + dir, "PATHEXT=.EXE"}, want)
	})
	t.Run("a name with an extension, then with each extension", func(t *testing.T) {
		dir := t.TempDir()
		want := makeFile(t, dir, "tool.bat.exe")
		requireFound(t, "tool.bat", []string{"PATH=" + dir}, want)
	})
	t.Run("a directory is not a match", func(t *testing.T) {
		first, second := t.TempDir(), t.TempDir()
		if err := os.Mkdir(filepath.Join(first, "tool.exe"), 0o755); err != nil {
			t.Fatal(err)
		}
		want := makeProgram(t, second, "tool")
		requireFound(t, "tool", []string{"PATH=" + pathOf(first, second)}, want)
	})
	// exec.LookPath skips empty entries on Windows; they do not mean the
	// current directory as on Unix. The current directory is not searched
	// on its own either: the request's PATH is all there is.
	t.Run("empty entries are skipped", func(t *testing.T) {
		t.Chdir(t.TempDir())
		makeProgram(t, ".", "tool")
		dir := t.TempDir()
		want := makeProgram(t, dir, "tool")
		requireFound(t, "tool", []string{"PATH=" + pathOf("", dir)}, want)
	})
	t.Run("the current directory is not searched", func(t *testing.T) {
		t.Chdir(t.TempDir())
		makeProgram(t, ".", "tool")
		requireNotFound(t, "tool", []string{"PATH=" + pathOf("", t.TempDir())})
	})
	t.Run("names that are never looked up", func(t *testing.T) {
		dir := t.TempDir()
		for _, name := range []string{"", ".", ".."} {
			requireNotFound(t, name, []string{"PATH=" + dir})
		}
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

// A request that sets only PATHEXT is looked up by the runner too, in the
// runner's PATH, and the error says which variable the request set.
func TestProgramCommandWithOnlyPathextFromTheRequest(t *testing.T) {
	dir := t.TempDir()
	want := makeFile(t, dir, "tool.run")
	t.Setenv("PATH", dir)
	requested := map[string]string{"pathext": ".RUN"}
	cmd, err := programCommand([]string{"tool"}, requested, commandEnvironment(requested))
	if err != nil || cmd.Path != want {
		t.Fatalf("got %v with error %v, want path %q", cmd, err, want)
	}
	_, err = programCommand([]string{"other"}, requested, commandEnvironment(requested))
	const message = `program "other" was not found in PATH with the PATHEXT that the request sets`
	if err == nil || err.Error() != message {
		t.Errorf("got error %v, want %q", err, message)
	}
}
