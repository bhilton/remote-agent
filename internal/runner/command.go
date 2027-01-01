package runner

import (
	"errors"
	"maps"
	"os"
	"os/exec"
	"slices"

	"github.com/bhilton/remote-agent/internal/process"
	"github.com/bhilton/remote-agent/internal/state"
)

type launcher func(*exec.Cmd, *run) (*started, error)

type started struct {
	pid  int
	tree processTree
	// The waiter can outlive tree.close if collection times out.
	wait func() exit
}

// start starts the command of the request and returns it with the process
// tree that it is the root of. The command gets no input: its stdin is the
// null device, because nothing can type to it (interactive input is a
// non-goal).
func (r *run) start(launch launcher) (*started, error) {
	dir, request := r.dir, r.request
	cmd, err := command(dir, request)
	if err != nil {
		return nil, err
	}
	cmd.Dir = request.Cwd
	if len(request.Env) != 0 {
		// Environ derives PWD from Dir on Unix only while Env is nil.
		// os/exec keeps the last entry, so explicit overrides still win.
		cmd.Env = append(cmd.Environ(), environment(request.Env)...)
	}
	outputs, err := openOutputs(dir, request.Capture)
	if err != nil {
		return nil, err
	}
	// The command has its own copies once it runs. The runner must not keep
	// the files open: on Windows that would stop anyone from removing them.
	defer outputs.close()
	outputs.attach(cmd)
	return launch(cmd, r)
}

func launchDefault(cmd *exec.Cmd, r *run) (*started, error) {
	return startTree(cmd, r.request.KeepsLeftovers())
}

// A nonzero command exit is a result even though os/exec returns an error.
func commandExit(cmd *exec.Cmd, err error) exit {
	state := cmd.ProcessState
	if state == nil {
		return exit{err: err}
	}
	return exit{code: exitCode(state), matchesForce: matchesForce(state)}
}

// command returns the command without its surroundings: a script goes to the
// platform's shell and an argument list is run as it is, with no shell
// (ADR 0017).
//
// A program named without a directory is found by exec.Command in the
// runner's own PATH, which is the agent's. The agent refuses a request that
// names its program that way and sets PATH (or PATHEXT on Windows) in env
// (ADR 0027, "Finding the program"), so no request has a PATH of its own
// that the search for its program passed over.
func command(dir process.Dir, request *process.RequestRecord) (*exec.Cmd, error) {
	switch {
	case request.ScriptFile != "":
		return shellCommand(dir.ScriptFile(request.ScriptFile), request.Cwd)
	case len(request.Argv) > 0:
		return exec.Command(request.Argv[0], request.Argv[1:]...), nil
	}
	return nil, errors.New("the request holds no command")
}

// environment returns the variables as entries, sorted by name. The order
// must not be that of the map: on Windows "PATH" and "Path" are one
// variable, and the later entry is the one the command gets. Sorted, it is
// the same entry every time.
func environment(variables map[string]string) []string {
	names := slices.Sorted(maps.Keys(variables))
	entries := make([]string, 0, len(names))
	for _, name := range names {
		entries = append(entries, name+"="+variables[name])
	}
	return entries
}

// outputs are the files that the command's stdout and stderr are opened on
// (ADR 0005). A nil file means the stream is discarded.
type outputs struct {
	stdout, stderr *os.File
}

func openOutputs(dir process.Dir, capture process.Capture) (outputs, error) {
	var opened outputs
	var err error
	if capture.Stdout == process.CaptureFile {
		if opened.stdout, err = openOutput(dir.StdoutFile()); err != nil {
			return outputs{}, err
		}
	}
	switch capture.Stderr {
	case process.CaptureStdout:
		// The same open file, so that both streams append at one position
		// and stay in the order they were written.
		opened.stderr = opened.stdout
	case process.CaptureFile:
		if opened.stderr, err = openOutput(dir.StderrFile()); err != nil {
			opened.close()
			return outputs{}, err
		}
	}
	return opened, nil
}

func openOutput(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, state.FileMode)
}

// attach makes the files the command's streams. A stream without a file is
// left unset, which the launcher connects to the null device.
func (o outputs) attach(cmd *exec.Cmd) {
	// A nil *os.File stored in the interface field would not be nil there.
	if o.stdout != nil {
		cmd.Stdout = o.stdout
	}
	if o.stderr != nil {
		cmd.Stderr = o.stderr
	}
}

func (o outputs) close() {
	if o.stdout != nil {
		_ = o.stdout.Close()
	}
	if o.stderr != nil && o.stderr != o.stdout {
		_ = o.stderr.Close()
	}
}
