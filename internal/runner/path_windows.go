package runner

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// windowsApplication mirrors Go's two Windows launch steps without changing
// argv[0]. CreateProcess itself resolves relative names against the runner.
func windowsApplication(cmd *exec.Cmd) (string, error) {
	// Command may have found a path but rejected it with exec.ErrDot.
	if cmd.Err != nil {
		return "", cmd.Err
	}
	path, err := executableExtension(cmd.Path, cmd.Dir)
	if err != nil || cmd.Dir == "" || filepath.IsAbs(path) {
		return path, err
	}

	// Like syscall.StartProcess, require a drive for relative names, even
	// when the requested directory is an extended path to a local drive.
	dir, err := syscall.FullPath(cmd.Dir)
	if err != nil {
		return "", err
	}
	drive := filepath.VolumeName(dir)
	if len(drive) != 2 {
		return "", syscall.EINVAL
	}
	if volume := filepath.VolumeName(path); volume != "" {
		if path == volume {
			return "", syscall.EINVAL
		}
		if !strings.EqualFold(volume, drive) {
			return syscall.FullPath(path)
		}
		path = path[len(volume):]
	} else if os.IsPathSeparator(path[0]) {
		return syscall.FullPath(drive + path)
	}
	return syscall.FullPath(dir + `\` + path)
}

// executableExtension follows os/exec's lookExtensions. Only ordinary
// relative names use Dir for the probe. Drive-relative and rooted names
// acquire an extension before the working directory changes.
func executableExtension(path, dir string) (string, error) {
	if path == "" || path == "." || path == ".." {
		return "", &exec.Error{Name: path, Err: exec.ErrNotFound}
	}
	if filepath.Base(path) == path {
		path = `.\` + path
	}
	// LookPath alone would try missing.exe.exe for an explicit missing.exe.
	if explicitExtension(filepath.Ext(path)) {
		return path, nil
	}
	if dir == "" || filepath.VolumeName(path) != "" || (len(path) > 1 && os.IsPathSeparator(path[0])) {
		return exec.LookPath(path)
	}
	probe := filepath.Join(dir, path)
	found, err := exec.LookPath(probe)
	if err != nil {
		return "", err
	}
	return path + strings.TrimPrefix(found, probe), nil
}

func explicitExtension(ext string) bool {
	if ext == "" {
		return false
	}
	list := os.Getenv("PATHEXT")
	if list == "" {
		list = ".com;.exe;.bat;.cmd"
	}
	for suffix := range strings.SplitSeq(strings.ToLower(list), ";") {
		if suffix != "" && strings.EqualFold(ext[1:], strings.TrimPrefix(suffix, ".")) {
			return true
		}
	}
	return false
}
