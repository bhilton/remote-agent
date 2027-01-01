//go:build !linux && !windows

package main

import (
	"context"
	"errors"
	"os/exec"
)

func runChild(context.Context, *exec.Cmd) error {
	return errors.New("installer containment requires Linux cgroup v2 or Windows jobs")
}
