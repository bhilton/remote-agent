//go:build linux || windows

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func installerCmd(t *testing.T, dir, role string) *exec.Cmd {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestInstallerHelper$")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "TEST_INSTALLER_ROLE="+role)
	cmd.Stderr = os.Stderr
	return cmd
}

// TestInstallerHelper runs as either the installer or its long-lived helper.
func TestInstallerHelper(t *testing.T) {
	switch os.Getenv("TEST_INSTALLER_ROLE") {
	case "":
		return
	case "success":
		os.Exit(0)
	case "descendant":
		if err := os.WriteFile("pid", []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
			t.Fatal(err)
		}
		time.Sleep(45 * time.Second)
	case "installer":
		cmd := installerCmd(t, ".", "descendant")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		for until := time.Now().Add(30 * time.Second); time.Now().Before(until); time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat("exit"); err == nil {
				os.Exit(0)
			}
		}
	}
	os.Exit(1)
}

func TestInstaller(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	dir := t.TempDir()
	err := runChild(ctx, installerCmd(t, dir, "success"))
	if !canContainInstaller(t) {
		if err == nil {
			t.Fatal("installer started without containment")
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := runChild(ctx, installerCmd(t, dir, "failure")); err == nil {
		t.Fatal("accepted nonzero installer exit")
	}
	for _, mode := range []string{"cancel", "exit"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			done := make(chan error, 1)
			cmd := installerCmd(t, dir, "installer")
			go func() { done <- runChild(ctx, cmd) }()
			var pid int
			for pid == 0 {
				select {
				case err := <-done:
					t.Fatalf("installer exited before child ready: %v", err)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				case <-time.After(10 * time.Millisecond):
					data, _ := os.ReadFile(filepath.Join(dir, "pid"))
					pid, _ = strconv.Atoi(string(data))
				}
			}
			gone := watchInstaller(t, pid)
			if gone() {
				t.Fatal("child was not running before stop")
			}
			if mode == "cancel" {
				cancel()
			} else if err := os.WriteFile(filepath.Join(dir, "exit"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if err == nil || strings.Contains(err.Error(), "unconfirmed") {
					t.Fatalf("expected installer failure with confirmed cleanup, got %v", err)
				}
				if mode == "cancel" && !errors.Is(err, context.Canceled) {
					t.Errorf("missing cancellation: %v", err)
				}
				if mode == "exit" && !strings.Contains(err.Error(), "did not drain") {
					t.Errorf("missing leftover: %v", err)
				}
				// After forced job termination Windows can report zero active
                // members before the process handle signals. Verify both observations.
                for until := time.Now().Add(5*time.Second); !gone() && time.Now().Before(until); {
                    time.Sleep(10*time.Millisecond)
                }
                if !gone() {
					t.Fatal("installer descendant survived")
				}
			case <-time.After(10 * time.Second):
				t.Fatal("installer cleanup hung")
			}
		})
	}
}
