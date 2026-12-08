package runner

import (
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
)

// errNotFound is what findProgram returns when no entry of PATH holds the
// program.
var errNotFound = errors.New("not found")

// programCommand returns the command that runs the program argv names, with
// the rest of argv as its arguments (ADR 0027, "Finding the program").
//
// A program named without a directory is looked up in the PATH the command
// runs with. os/exec looks only in the PATH of the runner's own process, so
// when the request sets one of the variables the lookup reads, the runner
// looks the program up itself, in env. Otherwise exec.Command does it and
// gives the same answer.
//
// requested is the request's env; env is the command's whole environment,
// as commandEnvironment builds it.
func programCommand(argv []string, requested map[string]string, env []string) (*exec.Cmd, error) {
	name := argv[0]
	set := searchVariablesSet(requested)
	if hasDirectory(name) || len(set) == 0 {
		return exec.Command(name, argv[1:]...), nil
	}
	path, err := findProgram(name, env)
	if err != nil {
		return nil, lookupError(name, set, err)
	}
	// The command sees argv[0] as the client sent it, as it would after
	// exec.Command; only Path names the file that is run.
	return &exec.Cmd{Path: path, Args: argv}, nil
}

// searchVariablesSet returns the variables of the lookup (searchVariables)
// that the request sets, in the order of searchVariables.
func searchVariablesSet(requested map[string]string) []string {
	var set []string
	for _, variable := range searchVariables {
		for name := range requested {
			if sameVariable(name, variable) {
				set = append(set, variable)
				break
			}
		}
	}
	return set
}

// lookupError says why the program cannot be run. A person reads it as the
// detail of a start_failed outcome.
func lookupError(name string, set []string, err error) error {
	if !errors.Is(err, errNotFound) {
		return err
	}
	if set[0] == "PATH" {
		return fmt.Errorf("program %q was not found in the PATH that the request sets", name)
	}
	return fmt.Errorf("program %q was not found in PATH with the %s that the request sets", name, strings.Join(set, " and "))
}

// relativeEntryError is the error for a program that was found through an
// entry of PATH that is not an absolute path. Such a match depends on the
// runner's working directory, which the client neither sees nor chooses;
// os/exec refuses it the same way (exec.ErrDot).
func relativeEntryError(name, entry string) error {
	return fmt.Errorf("program %q was found through the PATH entry %q, which is not an absolute path, and is not run", name, entry)
}

// lookupVariable returns the value of the last entry in env with the given
// name, compared as the operating system compares names (sameVariable). It
// is the entry os/exec gives the command, which keeps the last of each name.
func lookupVariable(env []string, name string) (string, bool) {
	for _, entry := range slices.Backward(env) {
		entryName, value, ok := splitEntry(entry)
		if ok && sameVariable(entryName, name) {
			return value, true
		}
	}
	return "", false
}

// splitEntry splits an environment entry into its name and value. On
// Windows some names begin with "=" (the current directory of each drive),
// so a "=" in the first place is part of the name, as os/exec reads it.
func splitEntry(entry string) (name, value string, ok bool) {
	i := strings.Index(entry, "=")
	if i == 0 {
		i = strings.Index(entry[1:], "=") + 1
	}
	if i <= 0 {
		return "", "", false
	}
	return entry[:i], entry[i+1:], true
}

// lookableName reports whether a name can be looked up at all. os/exec finds
// nothing for these names either.
func lookableName(name string) bool {
	switch name {
	case "", ".", "..":
		return false
	}
	return true
}
