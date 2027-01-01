package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alecthomas/kong"
)

func parseCommand(t *testing.T, argv ...string) commands {
	t.Helper()
	var cli commands
	parser, err := kong.New(&cli)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := parser.Parse(argv)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Selected().Name != argv[0] {
		t.Fatalf("wrong command %s", parsed.Selected().Name)
	}
	return cli
}

func prepared(t *testing.T) (runOptions, ready) {
	t.Helper()
	opts := runOptions{Workspace: t.TempDir(), Attempt: "trial", Digest: strings.Repeat("1", 64), Timeout: time.Second}
	record := ready{Version: 1, Attempt: opts.Attempt, Digest: opts.Digest, Entry: "project/plugin.py", Interpreter: "project/.venv/bin/python"}
	if runtime.GOOS == "windows" {
		record.Interpreter = "project/.venv/Scripts/python.exe"
	}
	for _, rel := range []string{record.Entry, record.Interpreter, "project/.venv/pyvenv.cfg"} {
		file := filepath.Join(opts.Workspace, rel)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, nil, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := publish(t.Context(), opts.Workspace, "ready", record); err != nil {
		t.Fatal(err)
	}
	return opts, record
}

func TestRunRejectsInvalidWorkspace(t *testing.T) {
	for _, name := range []string{"version", "digest", "attempt", "interpreter", "entry", "malformed", "duplicate", "missing interpreter", "missing entry", "missing config", "relative", "timeout"} {
		t.Run(name, func(t *testing.T) {
			opts, record := prepared(t)
			dir := opts.Workspace
			switch name {
			case "version":
				record.Version++
			case "digest":
				opts.Digest = strings.Repeat("a", 64)
			case "attempt":
				opts.Attempt = "other"
			case "interpreter":
				record.Interpreter = "project/plugin.py"
			case "entry":
				record.Entry = "project/../project/plugin.py"
			case "relative":
				opts.Workspace = "."
			case "timeout":
				opts.Timeout = 0
			case "malformed", "duplicate":
				path := filepath.Join(dir, "ready.json")
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if name == "malformed" {
					data = []byte("{")
				} else {
					data = append([]byte(`{"version":0,`), data[1:]...)
				}
				if err := os.WriteFile(path, data, 0600); err != nil {
					t.Fatal(err)
				}
			default:
				missing := map[string]string{"missing interpreter": record.Interpreter, "missing entry": record.Entry, "missing config": "project/.venv/pyvenv.cfg"}
				if err := os.Remove(filepath.Join(dir, missing[name])); err != nil {
					t.Fatal(err)
				}
			}
			if name != "malformed" && name != "duplicate" {
				if err := publish(t.Context(), dir, "ready", record); err != nil {
					t.Fatal(err)
				}
			}
			if err := opts.run(t.Context(), nil); err == nil {
				t.Fatal("invalid workspace accepted")
			}
			if _, err := os.Stat(filepath.Join(dir, "operations")); !os.IsNotExist(err) {
				t.Fatal("reserved before readiness checks", err)
			}
		})
	}
}

func TestRunPreparedOnce(t *testing.T) {
	opts, record := prepared(t)
	t.Setenv("PYTHONPATH", "untrusted")
	opts = parseCommand(t, "run", "--workspace", opts.Workspace, "--sha256", opts.Digest, "--attempt", opts.Attempt, "--timeout", "5s", "--", "--help", "a b", "").Run
	denied := errors.New("placement denied")
	err := opts.run(t.Context(), func(ctx context.Context, cmd *exec.Cmd) error {
		bin, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		want := []string{filepath.Join(opts.Workspace, record.Interpreter), "-I", "-B", filepath.Join(opts.Workspace, record.Entry), bin, filepath.Join(opts.Workspace, "operations")}
		if len(cmd.Args) != 10 || !slices.Equal(cmd.Args[:6], want) || !slices.Equal(cmd.Args[7:], []string{"--help", "a b", ""}) {
			t.Fatalf("plugin arguments: %q", cmd.Args)
		}
		if n, err := strconv.Atoi(cmd.Args[6]); err != nil || n <= 0 || n > 5000 {
			t.Fatalf("invalid budget %s", cmd.Args[6])
		}
		if _, ok := ctx.Deadline(); !ok || cmd.Dir != filepath.Join(opts.Workspace, "project") || slices.Contains(cmd.Environ(), "PYTHONPATH=untrusted") {
			t.Fatal("missing isolation")
		}
		return denied
	})
	if !errors.Is(err, denied) {
		t.Fatal(err)
	}
	if err := opts.run(t.Context(), nil); !errors.Is(err, os.ErrExist) {
		t.Fatalf("repeated run: %v", err)
	}
}

func TestRunDeadline(t *testing.T) {
	opts, _ := prepared(t)
	opts.Timeout = 100 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err := opts.run(ctx, func(ctx context.Context, _ *exec.Cmd) error {
		<-ctx.Done()
		return ctx.Err()
	})
	if !errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
		t.Fatalf("expected run deadline, got %v", err)
	}
}
