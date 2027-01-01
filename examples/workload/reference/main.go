// Command workload prepares and runs a Python plugin and supervises its tools.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"syscall"
	"time"

	"github.com/alecthomas/kong"
)

var idPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

type prepareOptions struct {
	Manifest  string        `required:"" help:"URL of workload.yaml."`
	Digest    string        `name:"sha256" required:"" help:"Trusted SHA-256 of workload.yaml in lowercase hex."`
	Workspace string        `required:"" help:"Absolute path to a new attempt directory."`
	Attempt   string        `required:"" help:"Unique attempt identifier."`
	Timeout   time.Duration `required:"" help:"Preparation time limit, for example 5m."`
}

type ready struct {
	Version     int    `json:"version"`
	Attempt     string `json:"attempt_id"`
	Digest      string `json:"manifest_sha256"`
	Interpreter string `json:"interpreter"`
	Entry       string `json:"entry"`
}

type commands struct {
	Prepare prepareOptions `cmd:"" help:"Fetch and verify a workload and its runtime."`
	Run     runOptions     `cmd:"" help:"Launch the prepared plugin once."`
	Exec    execOptions    `cmd:"" help:"Supervise one tool for the plugin."`
}

func main() {
	var cli commands
	command := kong.Parse(&cli, kong.Name("workload")).Selected().Name
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	var err error
	switch command {
	case "prepare":
		err = cli.Prepare.prepare(ctx, runChild)
	case "run":
		err = cli.Run.run(ctx, runChild)
	case "exec":
		err = cli.Exec.execute(ctx, runTool)
	}
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, command+":", err)
		os.Exit(1)
	}
}

func (p prepareOptions) prepare(parent context.Context, run func(context.Context, *exec.Cmd) error) error {
	if p.Timeout <= 0 {
		return errors.New("timeout must be positive")
	}
	if !idPattern.MatchString(p.Attempt) {
		return errors.New("invalid attempt ID")
	}
	if !digestPattern.MatchString(p.Digest) {
		return errors.New("invalid manifest sha256")
	}
	dir := p.Workspace
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return errors.New("workspace must be an absolute clean path")
	}
	ctx, cancel := context.WithTimeout(parent, p.Timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	// Claim the final path once. Relocating a venv can break installed scripts,
	// and reusing a failed directory could promote another attempt's files.
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	entry, dep, err := stage(ctx, dir, p.Manifest, p.Digest)
	if err != nil {
		return err
	}
	interpreter, err := install(ctx, dir, dep, run)
	if err != nil {
		return err
	}
	record := ready{Version: 1, Attempt: p.Attempt, Digest: p.Digest, Interpreter: interpreter, Entry: "project/" + entry}
	return publish(ctx, dir, "ready", record)
}

func publish(ctx context.Context, dir, name string, record any) error {
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, name+".tmp")
	if err := os.WriteFile(tmp, append(data, '\n'), 0600); err != nil {
		return err
	}
	// Never publish completion after observing cancellation during the write.
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, name+".json"))
}
