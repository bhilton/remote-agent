package runner

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/bhilton/remote-agent/internal/process"
)

// pathStandIn is the name, without a directory, under which the tests put a
// copy of the test binary into a directory of their own.
const pathStandIn = "path-stand-in"

// copyOfTestBinary copies the test binary into a new directory as
// pathStandIn and returns the directory. The copy plays the command as the
// test binary does.
func copyOfTestBinary(t *testing.T) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	file := filepath.Join(dir, pathStandIn)
	if runtime.GOOS == "windows" {
		file += ".exe"
	}
	if err := os.WriteFile(file, data, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// A program named without a directory is looked up in the PATH the command
// runs with (ADR 0027, F4). The first two cases guard the defect: the
// runner looked only in its own PATH, so the first ended as start_failed and
// the second ran a program the request had put out of reach.
func TestRunLooksUpTheProgramInThePathOfTheRequest(t *testing.T) {
	dir := copyOfTestBinary(t)
	empty := t.TempDir()

	t.Run("found only in the PATH of the request", func(t *testing.T) {
		path := strings.Join([]string{empty, dir}, string(filepath.ListSeparator))
		request := process.Request{
			Argv: []string{pathStandIn},
			Env:  map[string]string{commandVar: "arg0", "PATH": path},
		}
		p, processDir := ran(t, request)
		requireExited(t, p, 0)
		// The program sees the name the client sent, not the file found.
		if got := content(t, processDir.StdoutFile()); got != pathStandIn {
			t.Errorf("the program was started as %q, want %q", got, pathStandIn)
		}
	})
	t.Run("the runner's PATH is not searched as well", func(t *testing.T) {
		t.Setenv("PATH", dir+string(filepath.ListSeparator)+os.Getenv("PATH"))
		request := process.Request{
			Argv: []string{pathStandIn},
			Env:  map[string]string{commandVar: "arg0", "PATH": empty},
		}
		p, _ := ran(t, request)
		if p.Outcome != process.OutcomeStartFailed || !strings.Contains(p.Detail, "not found in the PATH that the request sets") {
			t.Errorf("outcome %q with detail %q, want start_failed because the PATH of the request does not have the program", p.Outcome, p.Detail)
		}
	})
	// A control: it passes without the fix too. A request that sets no PATH
	// gets the runner's.
	t.Run("the runner's PATH when the request sets none", func(t *testing.T) {
		t.Setenv("PATH", dir+string(filepath.ListSeparator)+os.Getenv("PATH"))
		p, _ := ran(t, process.Request{
			Argv: []string{pathStandIn},
			Env:  map[string]string{commandVar: "exit:5"},
		})
		requireExited(t, p, 5)
	})
}

// The request's variables come out in the same order every time. With the
// order of the map, the command and the lookup could each get a different
// one of "PATH" and "Path" on Windows.
func TestEnvironmentIsSortedByName(t *testing.T) {
	variables := map[string]string{}
	for i := range 20 {
		variables[fmt.Sprintf("VAR_%02d", 19-i)] = "x"
	}
	first := environment(variables)
	if !slices.IsSorted(first) {
		t.Fatalf("entries %q are not sorted", first)
	}
	for range 50 {
		if got := environment(variables); !reflect.DeepEqual(got, first) {
			t.Fatalf("entries came out as %q and as %q", first, got)
		}
	}
}

// The PATH the lookup reads is the one the command gets: os/exec keeps the
// last entry of each name (on Windows without regard to case), and so does
// lookupVariable. On Windows "Path" sorts after "PATH" and wins; elsewhere
// they are two variables and PATH is "PATH".
func TestLookupReadsThePathTheCommandGets(t *testing.T) {
	env := commandEnvironment(map[string]string{"PATH": "first", "Path": "second", "OTHER": "x"})
	looked, ok := lookupVariable(env, "PATH")
	if !ok {
		t.Fatal("no PATH in the environment")
	}
	var child []string
	for _, entry := range (&exec.Cmd{Env: env}).Environ() {
		if name, value, ok := splitEntry(entry); ok && sameVariable(name, "PATH") {
			child = append(child, value)
		}
	}
	if len(child) != 1 || child[0] != looked {
		t.Errorf("the lookup reads PATH %q, and the command gets %q", looked, child)
	}
	want := "first"
	if runtime.GOOS == "windows" {
		want = "second"
	}
	if looked != want {
		t.Errorf("PATH is %q, want %q", looked, want)
	}
}

// Unless the request sets a variable of the lookup and names the program
// without a directory, the command is exactly what exec.Command builds, so
// that requests the defect did not touch behave as they did before.
func TestProgramCommandLeavesOtherRequestsToExecCommand(t *testing.T) {
	withDirectory := filepath.Join(t.TempDir(), pathStandIn)
	cases := map[string]struct {
		argv      []string
		requested map[string]string
	}{
		"no variables":            {[]string{pathStandIn, "a"}, nil},
		"other variables":         {[]string{pathStandIn, "a"}, map[string]string{"OTHER": "x"}},
		"a name with a directory": {[]string{withDirectory, "a"}, map[string]string{"PATH": t.TempDir()}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := programCommand(c.argv, c.requested, commandEnvironment(c.requested))
			if err != nil {
				t.Fatal(err)
			}
			want := exec.Command(c.argv[0], c.argv[1:]...)
			if got.Path != want.Path || !reflect.DeepEqual(got.Args, want.Args) || fmt.Sprint(got.Err) != fmt.Sprint(want.Err) {
				t.Errorf("got path %q, arguments %q, error %v; exec.Command gives %q, %q, %v",
					got.Path, got.Args, got.Err, want.Path, want.Args, want.Err)
			}
		})
	}
}

// With PATH set by the request, the file found is run and argv stays as the
// client sent it; a program that is not there is refused with a reason a
// person can act on.
func TestProgramCommandLooksInThePathOfTheRequest(t *testing.T) {
	dir := t.TempDir()
	file := makeProgram(t, dir, "tool")
	requested := map[string]string{"PATH": dir}
	argv := []string{"tool", "an argument"}

	cmd, err := programCommand(argv, requested, commandEnvironment(requested))
	if err != nil {
		t.Fatal(err)
	}
	if cmd.Path != file || !reflect.DeepEqual(cmd.Args, argv) {
		t.Errorf("got path %q and arguments %q, want %q and %q", cmd.Path, cmd.Args, file, argv)
	}

	_, err = programCommand([]string{"no-such-tool"}, requested, commandEnvironment(requested))
	want := `program "no-such-tool" was not found in the PATH that the request sets`
	if err == nil || err.Error() != want {
		t.Errorf("got error %v, want %q", err, want)
	}
	if errors.Is(err, errNotFound) {
		t.Error("the error a person reads still wraps the bare errNotFound")
	}
}

// requireRelativeEntryRefused fails the test unless err refuses a program
// found through a PATH entry that is not an absolute path. Not finding the
// program at all is a different answer, and would hide the rule.
func requireRelativeEntryRefused(t *testing.T, found string, err error) {
	t.Helper()
	if err == nil || errors.Is(err, errNotFound) || !strings.Contains(err.Error(), "not an absolute path") {
		t.Errorf("got %q and error %v, want the match through a relative entry refused", found, err)
	}
}

// pathOf joins the directories into the value of PATH.
func pathOf(dirs ...string) string {
	return strings.Join(dirs, string(filepath.ListSeparator))
}

// requireFound fails the test unless findProgram finds the name in env at
// want.
func requireFound(t *testing.T, name string, env []string, want string) {
	t.Helper()
	found, err := findProgram(name, env)
	if err != nil || found != want {
		t.Errorf("found %q with error %v, want %q", found, err, want)
	}
}

// requireNotFound fails the test unless findProgram finds nothing for the
// name in env.
func requireNotFound(t *testing.T, name string, env []string) {
	t.Helper()
	found, err := findProgram(name, env)
	if !errors.Is(err, errNotFound) {
		t.Errorf("name %q: found %q with error %v, want not found", name, found, err)
	}
}
