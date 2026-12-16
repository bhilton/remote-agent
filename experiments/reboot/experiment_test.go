//go:build darwin || linux

package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const hostKey = "lima-fixture,[127.0.0.1]:55101 ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA\n"

func fixtureWriter(t *testing.T, dir string) func(string, string) {
	t.Helper()
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write("ssh.config", "Host lima-fixture\n  Hostname 127.0.0.1\n")
	return write
}

// Build once before isolating the command from real management tools.
func TestExperiment(t *testing.T) {
	tool := filepath.Join(t.TempDir(), "experiment")
	if out, err := exec.Command("go", "build", "-o", tool, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}
	for _, name := range []string{"MissingGuestTrust", "ObservedRestart"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			write := fixtureWriter(t, root)
			write("testprog", "unused")
			journal := filepath.Join(root, "run.jsonl")
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, tool, "run", "-instance", "fixture", "-helper", filepath.Join(root, "testprog"), "-evidence", journal, "-recovery-timeout", "6s")
			cmd.Env = []string{"PATH=" + root, "HOME=" + root}
			if name == "MissingGuestTrust" {
				write("ssh", "#!/bin/sh\necho ssh >> \"$HOME/actions\"\nexit 1\n")
			} else {
				write("ssh.known_hosts", hostKey)
				write("ssh", fakeSSH)
			}
			write("limactl", fakeLima)
			out, err := cmd.CombinedOutput()
			data, readErr := os.ReadFile(journal)
			if readErr != nil {
				t.Fatalf("read journal: %v; command: %s", readErr, out)
			}
			if name == "MissingGuestTrust" {
				// A first connection cannot supply its own trust pin.
				if err == nil || !strings.Contains(string(data), "infrastructure_error") {
					t.Fatalf("missing setup failure: %v %s; journal: %s", err, out, data)
				}
				actions, err := os.ReadFile(filepath.Join(root, "actions"))
				if err != nil || string(actions) != "list --format json fixture\n" {
					t.Fatalf("unexpected management actions: %v %s", err, actions)
				}
				return
			}
			if err != nil {
				t.Fatalf("run: %v %s; journal: %s", err, out, data)
			}
			checkRestart(t, root, data)
		})
	}
}

func checkRestart(t *testing.T, root string, data []byte) {
	t.Helper()
	var observations []string
	var events []string
	for line := range strings.Lines(string(data)) {
		var entry struct {
			Event, Status string
			BootID        string `json:"boot_id"`
		}
		if err := json.Unmarshal([]byte(line), &entry); err != nil || entry.Event == "" {
			t.Fatalf("invalid journal line %q", line)
		}
		events = append(events, entry.Event)
		if entry.Event == "observation" {
			observations = append(observations, entry.BootID)
		}
		if entry.Event == "result" && entry.Status != "passed" {
			t.Errorf("unexpected result: %s", line)
		}
	}
	if len(events) < 4 || events[len(events)-1] != "result" || !strings.Contains(strings.Join(events, ","), "probe,disruption_requested,") {
		t.Fatalf("event order: %v", events)
	}
	if len(observations) < 2 || observations[0] != "11111111-1111-4111-8111-111111111111" || observations[len(observations)-1] != "22222222-2222-4222-8222-222222222222" {
		t.Errorf("recovery boot IDs: %v", observations)
	}
	actions, err := os.ReadFile(filepath.Join(root, "actions"))
	if err != nil || strings.Count(string(actions), "restart ") != 1 {
		t.Errorf("expected one restart: %v %s", err, actions)
	}
	for name, want := range map[string]string{"request": "request\n", "setup": "unused", "probe": "probe\n", "observed": "observed\n"} {
		got, err := os.ReadFile(filepath.Join(root, name))
		if err != nil || string(got) != want {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
}

// Recovery can reach the old guest before restart processes the request.
// Force that ordering and keep Lima waiting until the new guest answers.
const fakeLima = `#!/bin/sh
echo "$*" >> "$HOME/actions"
wait_for() {
 i=0
 while [ "$i" -lt 120 ]; do
  [ -f "$1" ] && return 0
  /bin/sleep 0.05
  i=$((i+1))
 done
 return 1
}
case "$1" in
 list) echo '{"name":"fixture","status":"Running","vmType":"vz","arch":"aarch64","config":{"plain":true},"dir":"'"$HOME"'","sshAddress":"127.0.0.1","sshLocalPort":55101,"sshConfigFile":"'"$HOME"'/ssh.config"}' ;;
 restart)
  [ "$*" = "restart --force fixture" ] || exit 2
  /usr/bin/grep -q disruption_requested "$HOME/run.jsonl" || exit 3
  wait_for "$HOME/first" || exit 4
  echo request >> "$HOME/request"
  wait_for "$HOME/observed" || exit 5 ;;
 *) exit 6 ;;
esac
`

const fakeSSH = `#!/bin/sh
for option in StrictHostKeyChecking=yes ControlPath=none HostKeyAlias=lima-fixture GlobalKnownHostsFile=/dev/null KnownHostsCommand=none UpdateHostKeys=no UserKnownHostsFile=; do
 case "$*" in *"$option"*) ;; *) exit 21 ;; esac
done
case "$*" in *UserKnownHostsFile=*"$HOME"/ssh.known_hosts*) exit 22 ;; esac
old=11111111-1111-4111-8111-111111111111
for script do :; done
case "$script" in
 *sha256sum*systemd-run*)
  /bin/cat > "$HOME/setup"
  echo "$old" ;;
 *listen*)
  [ -f "$HOME/setup" ] || exit 23
  echo probe > "$HOME/probe" ;;
 *marker*boot_id*)
  [ -f "$HOME/probe" ] || exit 24
  if [ -f "$HOME/request" ]; then
   echo observed > "$HOME/observed"
   echo 22222222-2222-4222-8222-222222222222
  else
   echo first > "$HOME/first"
   echo "$old"
  fi ;;
 *) exit 25 ;;
esac
`
