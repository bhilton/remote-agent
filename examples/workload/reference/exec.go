package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

type execOptions struct {
	Results string   `required:"" help:"Absolute path of the operations directory."`
	ID      string   `required:"" help:"Unique operation identifier."`
	Mode    string   `required:"" enum:"duration,timeout" help:"Stop policy (duration or timeout)."`
	LimitMS int64    `name:"limit-ms" required:"" help:"Tool time limit in milliseconds."`
	Argv    []string `arg:"" help:"Absolute executable and arguments after --."`
}

type operationResult struct {
	Version  int    `json:"version"`
	ID       string `json:"id"`
	Mode     string `json:"mode"`
	LimitMS  int64  `json:"limit_ms"`
	Reason   string `json:"reason"`
	ExitCode *int   `json:"exit_code"`
	Forced   bool   `json:"forced"`
	Cleanup  string `json:"cleanup"`
}

func (e execOptions) execute(ctx context.Context, supervise func(context.Context, *exec.Cmd, string, time.Duration) (toolOutcome, error)) error {
	if !idPattern.MatchString(e.ID) || !filepath.IsLocal(e.ID) || !filepath.IsAbs(e.Results) || filepath.Clean(e.Results) != e.Results {
		return errors.New("expected a unique operation ID and clean absolute results directory")
	}
	if e.LimitMS < 1 || e.LimitMS > (24*time.Hour).Milliseconds() || len(e.Argv) == 0 || !filepath.IsAbs(e.Argv[0]) {
		return errors.New("expected a positive limit up to 24 hours and an absolute tool path")
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	dir := filepath.Join(e.Results, e.ID)
	// Claim before placement so concurrent uses cannot launch two tool trees.
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	cmd := exec.Command(e.Argv[0], e.Argv[1:]...)
	cmd.Dir = cwd
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	outcome, err := supervise(ctx, cmd, e.Mode, time.Duration(e.LimitMS)*time.Millisecond)
	if err != nil {
		return err
	}
	result := operationResult{
		Version: 1, ID: e.ID, Mode: e.Mode, LimitMS: e.LimitMS, Reason: outcome.Reason,
		ExitCode: outcome.ExitCode, Forced: outcome.Forced, Cleanup: "confirmed",
	}
	return publish(ctx, dir, "result", result)
}
