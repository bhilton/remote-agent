package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUsageErrors(t *testing.T) {
	cases := map[string]struct {
		args []string
		code int
		want string
	}{
		"no command":          {nil, ExitUsage, "Usage:"},
		"unknown command":     {[]string{"run"}, ExitUsage, `unknown command "run"`},
		"unknown option":      {[]string{"serve", "--listen", "x"}, ExitUsage, "flag provided but not defined"},
		"option without path": {[]string{"serve", "--config"}, ExitUsage, "flag needs an argument"},
		"extra argument":      {[]string{"serve", "--dev", "extra"}, ExitUsage, `unexpected argument "extra"`},
		"help":                {[]string{"serve", "--help"}, ExitOK, "Usage:"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var stderr bytes.Buffer
			if code := Run(context.Background(), tc.args, &stderr); code != tc.code {
				t.Errorf("exit code = %d, want %d", code, tc.code)
			}
			if !strings.Contains(stderr.String(), tc.want) {
				t.Errorf("stderr %q does not contain %q", stderr.String(), tc.want)
			}
		})
	}
}

// SEC-8: without --dev the agent refuses to start and says why.
func TestServeRefusesWithoutDev(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.json")
	if err := os.WriteFile(path, []byte(`{"listen": "127.0.0.1:0", "state_dir": "state"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if code := Run(context.Background(), []string{"serve", "--config", path}, &stderr); code != ExitFailed {
		t.Errorf("exit code = %d, want %d", code, ExitFailed)
	}
	if !strings.Contains(stderr.String(), "mutual TLS is not configured") {
		t.Errorf("stderr %q does not explain the refusal", stderr.String())
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(path), "state")); !os.IsNotExist(err) {
		t.Errorf("the state location was created before the refusal (stat error: %v)", err)
	}
}
