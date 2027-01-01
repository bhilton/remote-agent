//go:build linux || windows

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

func toolCmd(t *testing.T, role string) *exec.Cmd {
	cmd := installerCmd(t, ".", "")
	cmd.Args[1] = "-test.run=^TestToolHelper$"
	cmd.Env = append(os.Environ(), "TEST_TOOL_ROLE="+role, "GORACE=atexit_sleep_ms=0")
	return cmd
}

func TestToolHelper(t *testing.T) {
	switch os.Getenv("TEST_TOOL_ROLE") {
	case "zero-on-term":
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, syscall.SIGTERM)
		<-stop
		os.Exit(0)
	case "resist":
		signal.Ignore(syscall.SIGTERM)
		if err := os.WriteFile("ready", nil, 0600); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
	case "leftover":
		cmd := toolCmd(t, "resist")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		for until := time.Now().Add(10 * time.Second); time.Now().Before(until); time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat("ready"); err == nil {
				os.Exit(1)
			}
		}
		os.Exit(3)
	}
}

func TestToolOperations(t *testing.T) {
	if !canContainInstaller(t) {
		if _, err := runTool(t.Context(), installerCmd(t, t.TempDir(), "success"), "timeout", time.Second); err == nil {
			t.Fatal("launched tool without containment")
		}
		return
	}
	for _, role := range []string{"success", "failure"} {
		cmd := installerCmd(t, t.TempDir(), role)
		result, err := runTool(t.Context(), cmd, "duration", 15*time.Second)
		want := 0
		if role == "failure" {
			want = 1
		}
		if err != nil || result.Reason != "exit" || result.ExitCode == nil || *result.ExitCode != want || result.Forced {
			t.Fatalf("%s: %+v %v", role, result, err)
		}
	}
	for _, tc := range []struct {
		role, mode string
		limit      time.Duration
	}{
		{"zero-on-term", "timeout", 2 * time.Second},
		{"resist", "duration", 2 * time.Second},
		{"leftover", "timeout", 15 * time.Second},
	} {
		t.Run(tc.role, func(t *testing.T) {
			cmd := toolCmd(t, tc.role)
			cmd.Dir = t.TempDir()
			result, err := runTool(t.Context(), cmd, tc.mode, tc.limit)
			if err != nil {
				t.Fatal(err)
			}
			switch {
			case tc.role == "leftover":
				if result.Reason != "exit" || !result.Forced || result.ExitCode == nil || *result.ExitCode != 1 {
					t.Fatalf("lost original exit: %+v", result)
				}
			case tc.role == "zero-on-term" && runtime.GOOS == "linux":
				if result.Reason != "timeout" || result.Forced || result.ExitCode == nil || *result.ExitCode != 0 {
					t.Fatalf("timeout became success: %+v", result)
				}
			default:
				if result.Reason != tc.mode || !result.Forced || result.ExitCode != nil {
					t.Fatalf("forced code attributed to tool: %+v", result)
				}
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := runTool(ctx, installerCmd(t, t.TempDir(), "success"), "timeout", time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("missing cancellation: %v", err)
	}
}

func TestToolUnverifiedDrain(t *testing.T) {
	tree := invalidTree(t)
	// The direct tool succeeded but accounting failed, including after force.
	_, err := tree.supervise(t.Context(), func() (int, error) { return 0, nil }, "timeout", time.Now().Add(time.Hour))
	if err == nil || !strings.Contains(err.Error(), "cleanup unconfirmed") {
		t.Fatalf("failed accounting accepted: %v", err)
	}
}
