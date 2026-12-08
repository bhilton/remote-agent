//go:build windows

package runner

import (
	"os"
	"path/filepath"
	"strings"
)

// searchVariables are the variables a program lookup reads.
var searchVariables = []string{"PATH", "PATHEXT"}

// defaultExtensions are the extensions tried when PATHEXT is not set, the
// same as exec.LookPath's.
var defaultExtensions = []string{".com", ".exe", ".bat", ".cmd"}

// sameVariable reports whether two names are one variable. Windows compares
// them without regard to case.
func sameVariable(a, b string) bool {
	return strings.EqualFold(a, b)
}

// hasDirectory reports whether a program name has a directory or a drive in
// it, which makes it a path that is run as it is, without a lookup.
func hasDirectory(name string) bool {
	return strings.ContainsAny(name, `:\/`)
}

// findProgram looks the program up in the PATH of env by the rules of
// exec.LookPath on Windows, with the extensions of PATHEXT in env: the
// entries are tried in order, empty entries are skipped, and the first file
// that is not a directory is the match. A match that is not an absolute path
// is refused.
//
// Unlike exec.LookPath, the current directory is not searched before PATH:
// the request sets PATH, and the runner's current directory is not part of
// it.
func findProgram(name string, env []string) (string, error) {
	if !lookableName(name) {
		return "", errNotFound
	}
	path, _ := lookupVariable(env, "PATH")
	pathext, _ := lookupVariable(env, "PATHEXT")
	exts := extensions(pathext)
	for _, entry := range filepath.SplitList(path) {
		if entry == "" {
			continue
		}
		found, ok := withExtension(filepath.Join(entry, name), exts)
		if !ok {
			continue
		}
		if !filepath.IsAbs(found) {
			return "", relativeEntryError(name, entry)
		}
		return found, nil
	}
	return "", errNotFound
}

// extensions returns the extensions that PATHEXT lists, in lower case and
// each with its leading dot, or the default ones when PATHEXT is empty.
func extensions(pathext string) []string {
	if pathext == "" {
		return defaultExtensions
	}
	var exts []string
	for ext := range strings.SplitSeq(strings.ToLower(pathext), ";") {
		if ext == "" {
			continue
		}
		if ext[0] != '.' {
			ext = "." + ext
		}
		exts = append(exts, ext)
	}
	return exts
}

// withExtension returns the file that file names with one of the
// extensions. A file that already has an extension is tried as it is
// first, and then with each extension, so that a name like "tool.bat"
// also finds "tool.bat.exe". With no extensions at all, only the file
// itself is tried.
func withExtension(file string, exts []string) (string, bool) {
	if len(exts) == 0 || hasExtension(file) {
		if isFile(file) {
			return file, true
		}
	}
	for _, ext := range exts {
		if isFile(file + ext) {
			return file + ext, true
		}
	}
	return "", false
}

// hasExtension reports whether the last element of the path has a dot.
func hasExtension(file string) bool {
	dot := strings.LastIndex(file, ".")
	return dot >= 0 && strings.LastIndexAny(file, `:\/`) < dot
}

// isFile reports whether the path exists and is not a directory. Windows
// decides by the extension whether a file is a program, not by permissions.
func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
