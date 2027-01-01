package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

type runOptions struct {
	Workspace string        `required:"" help:"Absolute path of the prepared workspace."`
	Attempt   string        `required:"" help:"Expected attempt identifier."`
	Digest    string        `name:"sha256" required:"" help:"Expected manifest SHA-256."`
	Timeout   time.Duration `required:"" help:"Total run time limit."`
	Args      []string      `arg:"" optional:"" help:"Plugin arguments after --."`
}

func (r runOptions) readReady() (ready, error) {
	f, err := os.Open(filepath.Join(r.Workspace, "ready.json"))
	if err != nil {
		return ready{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil {
		return ready{}, err
	}
	var record ready
	if len(data) > 4096 || json.Unmarshal(data, &record) != nil {
		return ready{}, errors.New("invalid ready.json")
	}
	// Only prepare writes this file. Its canonical encoding excludes hidden
	// duplicate keys and extra fields that another reader might interpret.
	canonical, err := json.Marshal(record)
	if err != nil || !bytes.Equal(data, append(canonical, '\n')) || record.Version != 1 || record.Attempt != r.Attempt || record.Digest != r.Digest {
		return ready{}, errors.New("inconsistent ready.json")
	}
	interpreter := "project/.venv/bin/python"
	if runtime.GOOS == "windows" {
		interpreter = "project/.venv/Scripts/python.exe"
	}
	script, ok := strings.CutPrefix(record.Entry, "project/")
	if !ok || !entryName.MatchString(script) || record.Interpreter != interpreter {
		return ready{}, errors.New("invalid prepared paths")
	}
	for _, rel := range []string{record.Interpreter, record.Entry, "project/.venv/pyvenv.cfg"} {
		info, err := os.Stat(filepath.Join(r.Workspace, rel))
		if err != nil {
			return ready{}, err
		}
		if !info.Mode().IsRegular() {
			return ready{}, fmt.Errorf("expected regular file: %s", rel)
		}
	}
	return record, nil
}

func (r runOptions) run(parent context.Context, launch func(context.Context, *exec.Cmd) error) error {
	if !idPattern.MatchString(r.Attempt) || !digestPattern.MatchString(r.Digest) || !filepath.IsAbs(r.Workspace) || filepath.Clean(r.Workspace) != r.Workspace || r.Timeout < time.Millisecond {
		return errors.New("expected a valid attempt, digest, clean absolute workspace and at least a millisecond")
	}
	ctx, cancel := context.WithTimeout(parent, r.Timeout)
	defer cancel()
	record, err := r.readReady()
	if err != nil {
		return err
	}
	binary, err := os.Executable()
	if err != nil {
		return err
	}
	results := filepath.Join(r.Workspace, "operations")
	if err := os.Mkdir(results, 0700); err != nil {
		return err
	}
	deadline, _ := ctx.Deadline()
	remaining := time.Until(deadline).Milliseconds()
	if remaining < 1 {
		return context.DeadlineExceeded
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	args := []string{"-I", "-B", filepath.Join(r.Workspace, record.Entry), binary, results, strconv.FormatInt(remaining, 10)}
	cmd := exec.Command(filepath.Join(r.Workspace, record.Interpreter), append(args, r.Args...)...)
	cmd.Dir = filepath.Join(r.Workspace, "project")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	home := filepath.Join(r.Workspace, "home")
	cmd.Env = []string{"HOME=" + home, "TMPDIR=" + home}
	if runtime.GOOS == "windows" {
		cmd.Env = append(cmd.Env, "SystemRoot="+os.Getenv("SystemRoot"), "USERPROFILE="+home, "APPDATA="+home, "LOCALAPPDATA="+home, "TEMP="+home, "TMP="+home)
	}
	return launch(ctx, cmd)
}
