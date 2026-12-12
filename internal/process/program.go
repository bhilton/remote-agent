package process

import (
	"runtime"
	"strings"
)

// checkProgramLookup refuses a program named without a directory in a
// request whose env sets a variable of the program lookup (ADR 0027,
// "Finding the program"). The runner finds such a program as the standard
// library does, in the agent's own PATH, while the command runs with the
// PATH of the request. Without this check a name that is in both would run
// the agent's copy, and nothing would tell the client that its PATH did not
// decide what ran. It runs after checkCommand and checkEnv, so that an empty
// program or a bad variable name keeps its own message.
func (r *Request) checkProgramLookup() error {
	if len(r.Argv) == 0 {
		return nil
	}
	variable, refused := lookupConflict(runtime.GOOS, r.Argv[0], r.Env)
	if !refused {
		return nil
	}
	return invalid("argv",
		"the program %q is named without a directory, which the agent looks up in its own PATH, but env sets %s; give the program's full path, or use script",
		r.Argv[0], variable)
}

// lookupConflict reports whether, on the operating system goos, a request
// that runs program with env must be refused, and returns the canonical name
// of the first lookup variable that env sets. A variable set to "" is set.
func lookupConflict(goos, program string, env map[string]string) (string, bool) {
	if hasDirectory(goos, program) {
		return "", false
	}
	for _, variable := range lookupVariables(goos) {
		for name := range env {
			if sameVariable(goos, name, variable) {
				return variable, true
			}
		}
	}
	return "", false
}

// lookupVariables returns the variables ADR 0027 names for the program
// lookup, in the order the refusal names them: PATH, and on Windows PATHEXT.
func lookupVariables(goos string) []string {
	if goos == "windows" {
		return []string{"PATH", "PATHEXT"}
	}
	return []string{"PATH"}
}

// sameVariable reports whether two names are one variable: without regard
// to case on Windows, exactly elsewhere, where "Path" is a variable of its
// own.
func sameVariable(goos, a, b string) bool {
	if goos == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// hasDirectory reports whether a program name has a directory in it, by the
// test exec.LookPath makes before it searches PATH: a "/" on Unix, and on
// Windows one of ":", "\" or "/". On Windows os/exec still adds an extension
// from the runner's own PATHEXT to such a name when it has none; the request
// is accepted all the same, because ADR 0027 decides that a program named
// with a directory is not searched for, whatever env sets.
func hasDirectory(goos, name string) bool {
	if goos == "windows" {
		return strings.ContainsAny(name, `:\/`)
	}
	return strings.Contains(name, "/")
}
