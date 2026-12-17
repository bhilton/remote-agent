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

// TestStatus checks offline observations against the original assignment.
func TestStatus(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	const script = `#!/bin/sh
test "$*" = "list --format json fixture" || exit 1
if test -n "$FAIL"; then echo "$FAIL" >&2; exit 1; fi
echo "$REPLY"
`
	if err := os.WriteFile(filepath.Join(dir, "limactl"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	vm := Guest{Name: "fixture", guest: Instance{Name: "fixture", Dir: "/fixture"}}
	for _, tc := range []struct {
		reply, fail, status string
		want                error
	}{
		{`{"name":"fixture","dir":"/fixture","status":"Stopped"}`, "", "Stopped", nil},
		{`{"name":"fixture","dir":"/fixture","status":"Broken"}`, "", "Broken", nil},
		{`{"name":"fixture","dir":"/other","status":"Stopped"}`, "", "", ErrTrust},
		{`{"name":"other","dir":"/fixture","status":"Stopped"}`, "", "", ErrTrust},
		{`{"name":"fixture","dir":"/fixture","status":"unknown"}`, "", "", ErrTrust},
		{"{", "", "", ErrTrust},
		{"", "connection refused", "", ErrTransient},
		{"", "instance missing", "", ErrTrust},
	} {
		t.Setenv("REPLY", tc.reply)
		t.Setenv("FAIL", tc.fail)
		status, err := vm.Status(t.Context())
		if status != tc.status || !errors.Is(err, tc.want) {
			t.Errorf("%+v: %q %v", tc, status, err)
		}
		if status == "Stopped" {
			if _, err := vm.Inspect(t.Context()); !errors.Is(err, ErrTransient) {
				t.Fatal("offline SSH", err)
			}
		}
	}
}
