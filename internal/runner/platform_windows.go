//go:build windows

package runner

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
)

// utf8CodePage is the Windows code page number of UTF-8.
const utf8CodePage = 65001

// shellCommand returns the command that runs a script file with the command
// interpreter (ADR 0017).
//
// The interpreter is taken from the system directory and not looked up in
// PATH or ComSpec, so that the environment cannot put another program in its
// place.
//
// The command line is given whole instead of as an argument list. The
// interpreter does not read its command line by the rules that Go quotes
// arguments for. With /s it removes the outer pair of quotes and takes what
// is between them as it is, which is the one form that works for every
// path. /d keeps it from first running the commands that the registry names
// for every interpreter start, which have no place in a test.
func shellCommand(scriptPath, cwd string) (*exec.Cmd, error) {
	if cwd == "" {
		var err error
		cwd, err = os.Getwd()
		if err != nil {
			return nil, fmt.Errorf("cannot determine inherited working directory, supply an absolute drive-letter path for cwd: %w", err)
		}
	}
	if !absoluteDrivePath(cwd) {
		return nil, fmt.Errorf("Windows scripts require an absolute drive-letter working directory, got %q", cwd)
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, fmt.Errorf("finding the command interpreter: %w", err)
	}
	cmd := exec.Command(filepath.Join(system, "cmd.exe"))
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /d /s /c ""` + scriptPath + `""`}
	return cmd, nil
}

// cmd.exe can silently switch to the Windows directory for UNC and device
// paths, even an extended local path. Check the spelling it will receive.
func absoluteDrivePath(path string) bool {
	if len(path) < 3 || path[1] != ':' || !os.IsPathSeparator(path[2]) {
		return false
	}
	letter := path[0]
	return 'A' <= letter && letter <= 'Z' || 'a' <= letter && letter <= 'z'
}

// prepareConsole switches the runner's console to UTF-8 and makes the
// runner ignore break events on it.
//
// The runner has a console of its own, without a window, which the command
// inherits (package detach). The command interpreter reads a script file in
// the code page of its console. Left at the system's default, it would read
// the UTF-8 script file as that code page and garble every character
// outside ASCII; ADR 0026 has the measurement. Programs that write text in
// the console's code page write UTF-8 for the same reason, so captured
// output has one known encoding.
//
// The runner asks a process tree to stop with a break event on this console
// (tree.requestStop), and the event reaches the runner too. Go ends a
// program that receives one unless the program has asked to be told about
// it, so the runner asks, and never reads what it is told.
func prepareConsole() error {
	signal.Notify(make(chan os.Signal, 1), os.Interrupt)
	if err := windows.SetConsoleCP(utf8CodePage); err != nil {
		return fmt.Errorf("switching the console input to UTF-8: %w", err)
	}
	if err := windows.SetConsoleOutputCP(utf8CodePage); err != nil {
		return fmt.Errorf("switching the console output to UTF-8: %w", err)
	}
	return nil
}

// exitCode returns the exit code of a command that has ended. Windows exit
// codes are unsigned 32-bit numbers, and a crash reports a large one such as
// 0xC0000005.
func exitCode(state *os.ProcessState) int64 {
	return int64(uint32(state.ExitCode()))
}

func matchesForce(state *os.ProcessState) bool {
	return exitCode(state) == killExitCode
}
