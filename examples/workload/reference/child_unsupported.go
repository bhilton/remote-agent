//go:build !linux && !windows

package main

import (
	"context"
	"errors"
	"os/exec"
	"time"
)

func runChild(context.Context, *exec.Cmd) error {
	return errors.New("installer containment requires Linux cgroup v2 or Windows jobs")
}

func runTool(context.Context, *exec.Cmd, string, time.Duration) (toolOutcome, error) {
	return toolOutcome{}, errors.New("tool containment requires Linux cgroup v2 or Windows jobs")
}
