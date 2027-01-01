// Command workload prepares a private Python environment from a pinned manifest.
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

func main() {
	var cli struct {
		Prepare prepareOptions `cmd:"" help:"Fetch and verify a workload and its runtime."`
	}
	kong.Parse(&cli, kong.Name("workload"))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := cli.Prepare.prepare(ctx, runChild)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "prepare:", err)
		os.Exit(1)
	}
}

func (p prepareOptions) prepare(parent context.Context, run func(context.Context, *exec.Cmd) error) error {
	if p.Timeout <= 0 {
		return errors.New("timeout must be positive")
	}
	if !regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`).MatchString(p.Attempt) {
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
	return publish(ctx, dir, record)
}

func publish(ctx context.Context, dir string, record ready) error {
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, "ready.tmp")
	if err := os.WriteFile(tmp, append(data, '\n'), 0600); err != nil {
		return err
	}
	// Cancellation during the write must not leave a ready workspace.
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, "ready.json"))
}
