//go:build darwin || linux

package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T) []string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("HOME", dir)
	write := fixtureWriter(t, dir)
	write("ssh.known_hosts", hostKey)
	write("helper", "test")
	write("limactl", `#!/bin/sh
case "$1" in
 list)
 if [ "$SCENARIO" = broken ] && [ -f "$HOME/probed" ] && [ ! -f "$HOME/retry" ]; then
 echo retry > "$HOME/retry"
 echo '{"name":"fixture","status":"Broken","dir":"'"$HOME"'"}'
 exit 0
 fi
 port=55101
 if [ -f "$HOME/probed" ]; then port=55102; fi
 echo '{"name":"fixture","status":"Running","vmType":"vz","arch":"aarch64","config":{"plain":true},"dir":"'"$HOME"'","sshAddress":"127.0.0.1","sshLocalPort":'"$port"',"sshConfigFile":"'"$HOME"'/ssh.config"}' ;;
 restart)
 # SSH trust failure can cancel a launched restart before it writes anything.
 if [ "$SCENARIO" = key ]; then exec /bin/sleep 10; fi
 echo once >> "$HOME/action"
 if [ "$SCENARIO" = old ]; then exec /bin/sleep 10; fi
 exit 7 ;;
 *) exit 3 ;;
esac
`)
	write("ssh", `#!/bin/sh
old=11111111-1111-4111-8111-111111111111
case "$*" in
 *systemd-run*) echo "$old"; exit 0 ;;
 *listen*) [ "$SCENARIO" != dead ] || exit 4; echo probe > "$HOME/probed"; exit 0 ;;
esac
case "$*" in *"-p 55102"*) ;; *) exit 5 ;; esac
echo attempt >> "$HOME/tries"
case "$SCENARIO" in
 key) echo "Host key verification failed. Connection closed" >&2; exit 255 ;;
 missing) exit 41 ;;
 mismatch) exit 42 ;;
 old) echo "$old"; exit 0 ;;
 invalid) echo wrong; exit 0 ;;
 refused)
 if [ ! -f "$HOME/retry" ]; then
 echo retry > "$HOME/retry"
 echo "Connection refused" >&2
 exit 255
 fi ;;
esac
echo 22222222-2222-4222-8222-222222222222
`)
	return []string{"run", "-instance", "fixture", "-helper", filepath.Join(dir, "helper"), "-evidence", filepath.Join(dir, "journal"), "-recovery-timeout", "3s"}
}

func TestOutcome(t *testing.T) {
	for _, tc := range []struct {
		scenario, status, detail string
		tries                    int
	}{
		{"dead", "infrastructure_error", "probe:", 0},
		{"key", "infrastructure_error", "Host key verification failed", 1},
		{"missing", "inconclusive", "marker missing", 1},
		{"mismatch", "infrastructure_error", "marker mismatch", 1},
		{"invalid", "infrastructure_error", "invalid boot ID", 1},
		{"old", "inconclusive", "deadline exceeded", 2},
		{"broken", "passed", "guest not ready: Broken", 1},
		{"refused", "passed", `"exit":7`, 2},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			args := fixture(t)
			t.Setenv("SCENARIO", tc.scenario)
			if tc.scenario == "old" {
				args[len(args)-1] = "2s"
			}
			start := time.Now()
			err := run(args)
			if elapsed := time.Since(start); tc.scenario == "old" && (elapsed < 2*time.Second || elapsed > 5*time.Second) {
				t.Errorf("recovery took %v", elapsed)
			}
			journal, readErr := os.ReadFile(args[6])
			if readErr != nil || (err == nil) != (tc.status == "passed") || !strings.Contains(string(journal), tc.status) || !strings.Contains(string(journal), tc.detail) {
				t.Fatalf("run %v, read %v: %s", err, readErr, journal)
			}
			// Start succeeds before the restart script necessarily runs. A
			// failed observation can cancel it before its first instruction.
			launches := 0
			for line := range strings.Lines(string(journal)) {
				var entry struct{ Event string }
				if err := json.Unmarshal([]byte(line), &entry); err != nil {
					t.Fatalf("invalid journal line %q: %v", line, err)
				}
				if entry.Event == "launched" {
					launches++
				}
			}
			wantLaunches := 1
			if tc.tries == 0 {
				wantLaunches = 0
			}
			if launches != wantLaunches {
				t.Errorf("restart launches %d, want %d", launches, wantLaunches)
			}
			tries, _ := os.ReadFile(filepath.Join(os.Getenv("HOME"), "tries"))
			if strings.Count(string(tries), "attempt") != tc.tries {
				t.Errorf("attempts %q, want %d", tries, tc.tries)
			}
		})
	}
}

func TestInvalidOptions(t *testing.T) {
	args := fixture(t)
	for _, extra := range [][]string{{"-instance", "--all"}, {"-instance", "../x"}, {"-helper", ""}, {"-request-timeout", "0s"}, {"-helper-timeout", "3s"}, {"-recovery-timeout", "-1s"}, {"unexpected"}} {
		if err := run(append(args, extra...)); err == nil {
			t.Errorf("accepted %v", extra)
		}
	}
	if err := os.WriteFile(args[6], []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run(args); !errors.Is(err, os.ErrExist) {
		t.Errorf("existing evidence: %v", err)
	}
	if data, err := os.ReadFile(args[6]); err != nil || string(data) != "original" {
		t.Fatalf("journal changed: %q %v", data, err)
	}
}

type failIntent struct{}

func (failIntent) Write(p []byte) (int, error) {
	if strings.Contains(string(p), "disruption_requested") {
		return 0, io.ErrShortWrite
	}
	return len(p), nil
}

func TestEvidenceFailure(t *testing.T) {
	args := fixture(t)
	x := experiment{
		instance: "fixture", helper: args[4], request: time.Second, recovery: time.Second, lifetime: time.Minute,
		start: time.Now(), marker: "test", log: json.NewEncoder(failIntent{}),
	}
	if err := x.execute(); !errors.Is(err, io.ErrShortWrite) {
		t.Errorf("intent write: %v", err)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("HOME"), "action")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("action despite write failure: %v", err)
	}
}

type cancelOnRead struct {
	cancel context.CancelFunc
	reads  int
}

func (r *cancelOnRead) Read(p []byte) (int, error) {
	r.reads++
	r.cancel()
	return len(p), nil
}

func TestHelperDigestCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := &cancelOnRead{cancel: cancel}
	_, err := helperDigest(ctx, r, 8<<20)
	if !errors.Is(err, context.Canceled) || r.reads != 1 {
		t.Fatalf("hash after cancellation: %v, %d reads", err, r.reads)
	}
}

func TestHelperDigest(t *testing.T) {
	data := strings.Repeat("a", 65536) + "tail"
	got, err := helperDigest(t.Context(), strings.NewReader(data), int64(len(data)))
	if err != nil || got != fmt.Sprintf("%x", sha256.Sum256([]byte(data))) {
		t.Fatalf("digest across final partial chunk: %q, %v", got, err)
	}
}
