package process

import (
	"errors"
	"fmt"
	"path/filepath"
	"testing"
)

// refusalOf is the message for a program named without a directory in a
// request whose env sets variable.
func refusalOf(program, variable string) string {
	return fmt.Sprintf("argv: the program %q is named without a directory, which the agent looks up in its own PATH, but env sets %s; give the program's full path, or use script",
		program, variable)
}

// requireLookupRefused fails the test unless Normalize refuses the request as
// one whose program the agent would look up in the wrong PATH, naming
// variable.
func requireLookupRefused(t *testing.T, request Request, variable string) {
	t.Helper()
	err := request.Normalize()
	invalid, ok := errors.AsType[*InvalidError](err)
	if !ok {
		t.Fatalf("argv %q with env %q: error = %v, want an *InvalidError", request.Argv, request.Env, err)
	}
	if want := refusalOf(request.Argv[0], variable); invalid.Field != "argv" || err.Error() != want {
		t.Errorf("argv %q with env %q: field %q and message %q, want field argv and %q",
			request.Argv, request.Env, invalid.Field, err, want)
	}
}

// requireAccepted fails the test unless Normalize accepts the request.
func requireAccepted(t *testing.T, request Request) {
	t.Helper()
	if err := request.Normalize(); err != nil {
		t.Errorf("argv %q, script %q, env %q: %v", request.Argv, request.Script, request.Env, err)
	}
}

// A program named without a directory is looked up in the agent's PATH, so a
// request that also sets PATH is refused: its PATH would not decide what
// runs. An empty PATH is set as well.
func TestNormalizeRefusesAProgramWithoutDirectoryWhenEnvSetsPath(t *testing.T) {
	requireLookupRefused(t, Request{Argv: []string{"tool"}, Env: map[string]string{"PATH": "/x"}}, "PATH")
	requireLookupRefused(t, Request{Argv: []string{"tool", "a"}, Env: map[string]string{"PATH": ""}}, "PATH")
}

// The refusal is narrow: without a lookup variable, with a script, or with a
// program named with its directory, the request is accepted.
func TestNormalizeAcceptsOtherProgramLookups(t *testing.T) {
	withDirectory := filepath.Join(t.TempDir(), "tool")
	cases := map[string]Request{
		"no env":                     {Argv: []string{"tool"}},
		"other variables":            {Argv: []string{"tool"}, Env: map[string]string{"OTHER": "x"}},
		"a script with PATH":         {Script: "tool", Env: map[string]string{"PATH": "/x"}},
		"a directory, with PATH set": {Argv: []string{withDirectory}, Env: map[string]string{"PATH": "/x"}},
	}
	for name, request := range cases {
		t.Run(name, func(t *testing.T) {
			requireAccepted(t, request)
		})
	}
}

// An empty program or a bad variable name keeps its own message: the check
// of the lookup comes after them.
func TestNormalizeChecksTheCommandAndEnvBeforeTheLookup(t *testing.T) {
	for name, request := range map[string]Request{
		"empty program":       {Argv: []string{""}, Env: map[string]string{"PATH": "/x"}},
		"bad variable name":   {Argv: []string{"tool"}, Env: map[string]string{"PATH": "/x", "A=B": "x"}},
		"zero byte in a name": {Argv: []string{"to\x00ol"}, Env: map[string]string{"PATH": "/x"}},
	} {
		err := request.Normalize()
		if err == nil || err.Error() == refusalOf(request.Argv[0], "PATH") {
			t.Errorf("%s: error = %v, want the error of the earlier check", name, err)
		}
	}
}

// The rule of each operating system, checked on every machine: Windows
// compares variable names without regard to case, reads PATHEXT as well, and
// takes a backslash or a drive for a directory; Unix does none of these.
func TestLookupConflict(t *testing.T) {
	path := map[string]string{"PATH": "x"}
	cases := []struct {
		goos, program string
		env           map[string]string
		// variable is the one the refusal names, or "" when the request is
		// accepted.
		variable string
	}{
		{"windows", "tool", map[string]string{"Path": "x"}, "PATH"},
		{"windows", "tool", map[string]string{"path": "x"}, "PATH"},
		{"windows", "tool", map[string]string{"PATHEXT": ".RUN"}, "PATHEXT"},
		{"windows", "tool", map[string]string{"PathExt": ".RUN"}, "PATHEXT"},
		{"windows", "tool", map[string]string{"PATHEXT": ".RUN", "PATH": "x"}, "PATH"},
		{"windows", "tool", map[string]string{"pathext": ".RUN", "path": "x"}, "PATH"},
		{"windows", `bin\tool`, path, ""},
		{"windows", "bin/tool", path, ""},
		{"windows", "c:tool", path, ""},
		{"windows", "tool", map[string]string{"OTHER": "x"}, ""},
		{"linux", "tool", path, "PATH"},
		{"linux", "tool", map[string]string{"Path": "x"}, ""},
		{"linux", "tool", map[string]string{"path": "x"}, ""},
		{"linux", "tool", map[string]string{"PATHEXT": "x"}, ""},
		{"linux", `a\b`, path, "PATH"},
		{"linux", "c:tool", path, "PATH"},
		{"linux", "bin/tool", path, ""},
		{"darwin", "tool", map[string]string{"Path": "x"}, ""},
		{"darwin", `a\b`, path, "PATH"},
	}
	for _, c := range cases {
		variable, refused := lookupConflict(c.goos, c.program, c.env)
		if refused != (c.variable != "") || variable != c.variable {
			t.Errorf("%s, program %q, env %q: refused %v naming %q, want %q", c.goos, c.program, c.env, refused, variable, c.variable)
		}
	}
}
