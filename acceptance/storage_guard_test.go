//go:build !acceptance_bundle && !windows

package acceptance

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestStorageGuard exercises the shipped condition without privileged mounts.
func TestStorageGuard(t *testing.T) {
	covers(t, "OPS-4", "OPS-5", "PLAT-4", "ADR 0048")
	target := t.TempDir()
	const uuid = "12345678-abcd-4abc-8def-001122334455"
	good := target + " " + uuid + " rw,relatime rw / 27\n"
	dir := t.TempDir()
	const stub = `#!/bin/sh
test "$*" = "--kernel -rn -o TARGET,UUID,VFS-OPTIONS,FS-OPTIONS,FSROOT,ID" || exit 2
printf '%s' "$ROWS"
exit "$STATUS"
`
	if err := os.WriteFile(filepath.Join(dir, "findmnt"), []byte(stub), 0755); err != nil {
		t.Fatal(err)
	}
	// Supply Linux fdinfo on any test host and use the real awk expression.
	const fdinfo = `#!/bin/sh
test "$2" = /proc/self/fdinfo/3 || exit 2
printf 'pos:\t0\nmnt_id:\t27\n' | /usr/bin/awk "$1"
`
	if err := os.WriteFile(filepath.Join(dir, "awk"), []byte(fdinfo), 0755); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name, rows, status, reason string
		args                       []string
	}{
		{"healthy", good, "0", "", nil},
		// A bind mount over the parent can hide a single valid mount entry.
		{"hidden by parent", strings.Replace(good, "/ 27", "/ 28", 1), "0", "hidden", nil},
		{"invalid mount ID", strings.Replace(good, "/ 27", "/ unknown", 1), "0", "malformed", nil},
		{"stacked", good + good, "0", "ambiguous", nil},
		{"incomplete", good, "1", "cannot inspect", nil},
		{"missing", "/  rw rw /\n", "0", "not mounted", nil},
		{"wrong UUID", strings.Replace(good, "12345678", "87654321", 1), "0", "UUID", nil},
		{"missing UUID", strings.Replace(good, uuid, "", 1), "0", "malformed", nil},
		{"read-only mount", strings.Replace(good, "rw,", "ro,", 1), "0", "read-only", nil},
		{"read-only filesystem", strings.Replace(good, " rw /", " ro /", 1), "0", "read-only", nil},
		{"conflicting options", strings.Replace(good, "rw,", "rw,ro,", 1), "0", "read-only", nil},
		{"unknown options", strings.Replace(good, "rw,", "norw,", 1), "0", "writable", nil},
		{"subtree", strings.Replace(good, " / ", " /sub ", 1), "0", "root", nil},
		{"nested mount", good + target + "/state  rw rw /\n", "0", "nested", nil},
		{"similar path", good + target + "2  rw rw /\n", "0", "", nil},
		{"missing argument", good, "0", "usage", []string{target}},
		{"extra argument", good, "0", "usage", []string{target, uuid, "extra"}},
		{"relative", good, "0", "path", []string{"srv/cache", uuid}},
		{"ambiguous", good, "0", "path", []string{"/srv//cache", uuid}},
		{"traversal", good, "0", "path", []string{"/srv/../cache", uuid}},
		{"space", good, "0", "path", []string{"/srv/my cache", uuid}},
		{"malformed UUID", good, "0", "UUID", []string{target, strings.Repeat("a", 36)}},
		{"uppercase UUID", good, "0", "UUID", []string{target, strings.ToUpper(uuid)}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			args := tt.args
			if args == nil {
				args = []string{target, uuid}
			}
			cmd := exec.Command(filepath.Join(contractRoot, "deploy/systemd/verify-storage"), args...)
			cmd.Env = []string{"PATH=" + dir + ":/usr/bin:/bin", "ROWS=" + tt.rows, "STATUS=" + tt.status}
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			err := cmd.Run()
			if tt.reason == "" {
				if err != nil {
					t.Fatalf("%v: %s", err, stderr.String())
				}
				return
			}
			if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 || !strings.Contains(stderr.String(), tt.reason) {
				t.Fatalf("want refusal mentioning %q, got %v: %s", tt.reason, err, stderr.String())
			}
		})
	}
}
