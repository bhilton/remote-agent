//go:build linux

package cli

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"syscall"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/internal/runner"
)

// Reproduce main's signal handling so SIGTERM cancels the CLI context.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "containment-probe" {
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
		if os.Getenv("TEST_PROBE_STALL") == "1" {
			time.Sleep(10 * time.Second)
		}
		code := Run(ctx, os.Args[1:], os.Stdout, os.Stderr)
		stop()
		os.Exit(code)
	}
	os.Exit(m.Run())
}

func TestContainmentProbeDelegated(t *testing.T) {
	if os.Getenv("REMOTE_AGENT_CGROUP") != "1" {
		t.Skip("requires delegated cgroup v2")
	}
	if err := runner.CheckContainment(t.Context(), os.Args[0], "cgroup"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_PROBE_STALL", "1")
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := runner.CheckContainment(ctx, os.Args[0], "cgroup"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("stalled probe: %v", err)
	}
}
