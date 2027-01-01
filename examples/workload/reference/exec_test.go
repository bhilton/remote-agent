package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestExecResult(t *testing.T) {
	root := t.TempDir()
	argv := []string{filepath.Join(root, "tool path"), "a b", "--limit-ms", "5", "", "--", "a,b"}
	args := []string{"exec", "--results", root, "--id", "A", "--mode", "timeout", "--limit-ms", "350", "--"}
	opts := parseCommand(t, append(args, argv...)...).Exec
	result := filepath.Join(root, "A", "result.json")
	err := opts.execute(t.Context(), func(_ context.Context, cmd *exec.Cmd, mode string, limit time.Duration) (toolOutcome, error) {
		if !slices.Equal(cmd.Args, argv) || mode != "timeout" || limit != 350*time.Millisecond || !filepath.IsAbs(cmd.Dir) || cmd.Stdout != os.Stdout || cmd.Stderr != os.Stderr {
			t.Fatalf("wrong command: %q %s %v", cmd.Args, mode, limit)
		}
		if _, err := os.Stat(result); !os.IsNotExist(err) {
			t.Fatalf("result before drain: %v", err)
		}
		code := 0
		return toolOutcome{Reason: "timeout", ExitCode: &code, Forced: true}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(result)
	const want = `{"version":1,"id":"A","mode":"timeout","limit_ms":350,"reason":"timeout","exit_code":0,"forced":true,"cleanup":"confirmed"}`
	if err != nil || string(data) != want+"\n" {
		t.Fatalf("unexpected result %s: %v", data, err)
	}
	if err := opts.execute(t.Context(), nil); !errors.Is(err, os.ErrExist) {
		t.Fatalf("repeated operation: %v", err)
	}
}

func TestExecWithholdsFailedResult(t *testing.T) {
	for _, failure := range []string{"denied placement", "failed drain", "cancelled", "failed publication"} {
		t.Run(failure, func(t *testing.T) {
			root := t.TempDir()
			opts := execOptions{Results: root, ID: "A", Mode: "duration", LimitMS: 1, Argv: []string{filepath.Join(root, "tool")}}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			err := opts.execute(ctx, func(context.Context, *exec.Cmd, string, time.Duration) (toolOutcome, error) {
				switch failure {
				case "cancelled":
					cancel()
				case "failed publication":
					if err := os.Mkdir(filepath.Join(root, "A", "result.tmp"), 0700); err != nil {
						t.Fatal(err)
					}
				default:
					return toolOutcome{}, errors.New(failure)
				}
				return toolOutcome{Reason: "duration"}, nil
			})
			if err == nil {
				t.Fatal("operation did not fail")
			}
			if _, err := os.Stat(filepath.Join(root, "A", "result.json")); !os.IsNotExist(err) {
				t.Fatal("unexpected result", err)
			}
		})
	}
}

func TestExecRejectsBadRequest(t *testing.T) {
	for name, change := range map[string]func(*execOptions){
		"ID":               func(o *execOptions) { o.ID = "../A" },
		"relative results": func(o *execOptions) { o.Results = "." },
		"relative tool":    func(o *execOptions) { o.Argv[0] = "tool" },
		"no timeout":       func(o *execOptions) { o.LimitMS = 0 },
		"too long":         func(o *execOptions) { o.LimitMS = (24 * time.Hour).Milliseconds() + 1 },
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			opts := execOptions{Results: root, ID: "A", Mode: "duration", LimitMS: 1, Argv: []string{filepath.Join(root, "tool")}}
			change(&opts)
			if err := opts.execute(t.Context(), nil); err == nil {
				t.Fatal("invalid operation accepted")
			}
		})
	}
}
