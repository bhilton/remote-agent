//go:build !linux && !windows

package main

import (
	"os"
	"os/exec"
	"testing"
)

func TestInstallerUnsupported(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := runChild(t.Context(), cmd); err == nil || cmd.Process != nil {
		t.Fatal("expected refusal before launch")
	}
}
