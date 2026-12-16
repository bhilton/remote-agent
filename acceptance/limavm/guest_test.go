//go:build darwin || linux

package limavm

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestForwardFailure distinguishes transport loss from lost assignment.
func TestForwardFailure(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	for name, script := range map[string]string{
		"limactl": `#!/bin/sh
echo '{"name":"fixture","status":"Running","vmType":"vz","arch":"aarch64","config":{"plain":true},"dir":"/fixture","sshAddress":"127.0.0.1","sshLocalPort":55101,"sshConfigFile":"/fixture/ssh.config"}'
`,
		"ssh": `#!/bin/sh
echo "$DIAGNOSTIC" >&2
exit 255
`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name, diagnostic string
		limit            time.Duration
		want             error
	}{
		{"fixture", "Connection reset", time.Second, ErrTransient},
		{"fixture", "Host key verification failed. Connection closed", time.Second, ErrTrust},
		{"other", "", time.Second, ErrTrust},
		{"fixture", "", 0, ErrTransient},
	} {
		t.Setenv("DIAGNOSTIC", tc.diagnostic)
		vm := Guest{Name: tc.name}
		_, err := vm.Forward(t.Context(), filepath.Join(dir, "api"), "127.0.0.1:12345", tc.limit)
		if !errors.Is(err, tc.want) || errors.Is(err, ErrTrust) != (tc.want == ErrTrust) {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}
