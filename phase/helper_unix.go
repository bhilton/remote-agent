//go:build linux || darwin

package main

import (
	"os/exec"
	"syscall"
)

func spawnHelper(cmd *exec.Cmd) error {
	// A fresh session escapes process-group-only cleanup.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
