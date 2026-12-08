//go:build unix

package runner

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// searchVariables are the variables a program lookup reads.
var searchVariables = []string{"PATH"}

// sameVariable reports whether two names are one variable. Unix compares
// them exactly.
func sameVariable(a, b string) bool {
	return a == b
}

// hasDirectory reports whether a program name has a directory in it, which
// makes it a path that is run as it is, without a lookup.
func hasDirectory(name string) bool {
	return strings.Contains(name, "/")
}

// findProgram looks the program up in the PATH of env by the rules of
// exec.LookPath on Unix: the entries are tried in order, an empty entry
// means the current directory, and the first executable file that is not a
// directory is the match. A match that is not an absolute path is refused.
func findProgram(name string, env []string) (string, error) {
	if !lookableName(name) {
		return "", errNotFound
	}
	path, _ := lookupVariable(env, "PATH")
	for _, entry := range filepath.SplitList(path) {
		dir := entry
		if dir == "" {
			// As in a Unix shell, an empty entry is the current directory.
			dir = "."
		}
		candidate := filepath.Join(dir, name)
		if !isExecutable(candidate) {
			continue
		}
		if !filepath.IsAbs(candidate) {
			return "", relativeEntryError(name, entry)
		}
		return candidate, nil
	}
	return "", errNotFound
}

// isExecutable reports whether the file exists, is not a directory, and may
// be run by the runner's effective user. It checks the way exec.LookPath
// does: by asking the system, and by the permission bits where the system
// cannot answer.
func isExecutable(file string) bool {
	info, err := os.Stat(file)
	if err != nil || info.IsDir() {
		return false
	}
	err = unix.Faccessat(unix.AT_FDCWD, file, unix.X_OK, unix.AT_EACCESS)
	if err == nil {
		return true
	}
	// ENOSYS: the check is not available. EPERM: a Linux container's
	// seccomp filter can refuse it.
	if err != unix.ENOSYS && err != unix.EPERM {
		return false
	}
	return info.Mode()&0o111 != 0
}
