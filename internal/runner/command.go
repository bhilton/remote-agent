package runner

import (
	"errors"
	"fmt"
	"os"
	"os/exec"

	"github.com/bhilton/remote-agent/internal/process"
	"github.com/bhilton/remote-agent/internal/state"
)

// start starts the command of the request and returns it with the process
// tree that it is the root of. The command gets no input: its stdin is the
// null device, because nothing can type to it (interactive input is a
// non-goal).
func start(dir process.Dir, request *process.RequestRecord) (*exec.Cmd, *tree, error) {
	cmd, err := command(dir, request)
	if err != nil {
		return nil, nil, err
	}
	cmd.Dir = request.Cwd
	if len(request.Env) > 0 {
		// Later entries win, so the request's variables replace the
		// agent's.
		cmd.Env = append(os.Environ(), environment(request.Env)...)
	}
	outputs, err := openOutputs(dir, request.Capture)
	if err != nil {
		return nil, nil, err
	}
	// The command has its own copies once it runs. The runner must not keep
	// the files open: on Windows that would stop anyone from removing them.
	defer outputs.close()
	outputs.attach(cmd)
	prepareTree(cmd)
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	tree, err := newTree(cmd)
	if err != nil {
		return nil, nil, fmt.Errorf("the command was started but could not be tracked: %w", err)
	}
	return cmd, tree, nil
}

// command returns the command without its surroundings: a script goes to the
// platform's shell and an argument list is run as it is, with no shell
// (ADR 0017).
func command(dir process.Dir, request *process.RequestRecord) (*exec.Cmd, error) {
	switch {
	case request.ScriptFile != "":
		return shellCommand(dir.ScriptFile(request.ScriptFile))
	case len(request.Argv) > 0:
		return exec.Command(request.Argv[0], request.Argv[1:]...), nil
	}
	return nil, errors.New("the request holds no command")
}

func environment(variables map[string]string) []string {
	entries := make([]string, 0, len(variables))
	for name, value := range variables {
		entries = append(entries, name+"="+value)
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
// left unset, which os/exec connects to the null device.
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
