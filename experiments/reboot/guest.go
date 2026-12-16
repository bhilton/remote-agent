package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Keep draining both pipes even when a command exceeds the capture limit.
type capture struct {
	buf       bytes.Buffer
	truncated bool
}

func (c *capture) Write(p []byte) (int, error) {
	n := min(len(p), 128*1024-c.buf.Len())
	c.buf.Write(p[:n])
	if n < len(p) {
		c.truncated = true
	}
	return len(p), nil
}

func (c *capture) String() string {
	if c.truncated {
		return c.buf.String() + "[truncated]"
	}
	return c.buf.String()
}

func command(ctx context.Context, name string, args ...string) (*exec.Cmd, *capture, *capture) {
	cmd := exec.CommandContext(ctx, name, args...)
	out, diag := new(capture), new(capture)
	cmd.Stdout, cmd.Stderr = out, diag
	cmd.WaitDelay = 500 * time.Millisecond
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	return cmd, out, diag
}

type instance struct {
	Name, Status, VMType, Arch, Dir, SSHAddress, SSHConfigFile string
	SSHLocalPort                                               int
	Config                                                     struct{ Plain bool }
}

var transient = errors.New("guest not ready")

func (x *experiment) inspect(ctx context.Context) (instance, error) {
	var g instance
	cmd, out, diag := command(ctx, "limactl", "list", "--format", "json", x.instance)
	err := cmd.Run()
	if ctx.Err() != nil {
		return g, fmt.Errorf("%w: list: %v", transient, ctx.Err())
	}
	if err != nil {
		return g, fmt.Errorf("list: %w: %s", err, diag)
	}
	if err := json.Unmarshal([]byte(out.String()), &g); err != nil {
		return g, err
	}
	if g.Name != x.instance || !filepath.IsAbs(g.Dir) || x.guest.Dir != "" && g.Dir != x.guest.Dir {
		return g, errors.New("instance assignment mismatch")
	}
	switch g.Status {
	// Lima 2.3.1 also reports Broken while the host agent socket
	// is unavailable during restart. Never connect in this state.
	case "Stopped", "Stopping", "Starting", "Broken":
		return g, fmt.Errorf("%w: %s", transient, g.Status)
	case "Running":
	default:
		return g, fmt.Errorf("unexpected status %q", g.Status)
	}
	if g.VMType != "vz" || g.Arch != "aarch64" || !g.Config.Plain ||
		g.SSHAddress != "127.0.0.1" || g.SSHLocalPort < 1 || g.SSHLocalPort > 65535 || g.SSHConfigFile != filepath.Join(g.Dir, "ssh.config") {
		return g, errors.New("expected a plain VZ ARM64 instance with local SSH")
	}
	return g, nil
}

func (x *experiment) pinKey(dir string) (string, error) {
	g := x.guest
	data, err := os.ReadFile(filepath.Join(g.Dir, "ssh.known_hosts"))
	if err != nil {
		return "", err
	}
	alias := "lima-" + g.Name
	parts := strings.Fields(string(data))
	if len(parts) != 3 || parts[0] != fmt.Sprintf("%s,[127.0.0.1]:%d", alias, g.SSHLocalPort) || parts[1] != "ssh-ed25519" {
		return "", errors.New("unexpected Lima host key entry")
	}
	blob, err := base64.StdEncoding.DecodeString(parts[2])
	if err != nil || len(blob) != 51 || !bytes.HasPrefix(blob, []byte("\x00\x00\x00\x0bssh-ed25519\x00\x00\x00\x20")) {
		return "", errors.New("invalid host key")
	}
	hash := sha256.Sum256(blob)
	config, err := os.ReadFile(g.SSHConfigFile)
	if err != nil {
		return "", err
	}
	x.config = filepath.Join(dir, "ssh.config")
	if err := os.WriteFile(x.config, config, 0600); err != nil {
		return "", err
	}
	x.pin = filepath.Join(dir, "known_hosts")
	// Lima rewrites its file when the forwarded port changes. Only the
	// original alias and key authenticate the returning guest.
	err = os.WriteFile(x.pin, []byte(alias+" ssh-ed25519 "+parts[2]+"\n"), 0600)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(hash[:]), err
}

func (x *experiment) ssh(ctx context.Context, g instance, script string, input *os.File) (string, error) {
	alias := "lima-" + g.Name
	cmd, out, diag := command(ctx, "ssh", "-T", "-F", x.config, "-p", strconv.Itoa(g.SSHLocalPort),
		"-o", "Hostname=127.0.0.1", "-o", "HostKeyAlias="+alias, "-o", "StrictHostKeyChecking=yes",
		// A configured command can supply additional trusted keys even
		// when the known-hosts files are pinned.
		"-o", "KnownHostsCommand=none",
		"-o", "UserKnownHostsFile="+strconv.Quote(x.pin), "-o", "GlobalKnownHostsFile=/dev/null",
		"-o", "UpdateHostKeys=no", "-o", "ControlPath=none", "-o", "ControlMaster=no", "-o", "BatchMode=yes",
		"-o", "HostKeyAlgorithms=ssh-ed25519", "-o", "VerifyHostKeyDNS=no", alias, script)
	if input != nil {
		cmd.Stdin = input
	}
	err := cmd.Run()
	msg := diag.String()
	if ctx.Err() != nil && (err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() < 0) {
		return "", fmt.Errorf("%w: ssh: %v", transient, ctx.Err())
	}
	if err == nil {
		return strings.TrimSuffix(out.String(), "\n"), nil
	}
	if cmd.ProcessState != nil {
		switch cmd.ProcessState.ExitCode() {
		case 41:
			return "", fmt.Errorf("%w: marker missing", inconclusive)
		case 42:
			return "", errors.New("marker mismatch")
		case 255:
			if temporarySSH(msg) {
				return "", fmt.Errorf("%w: %s", transient, msg)
			}
		}
	}
	return "", fmt.Errorf("ssh: %w: %s", err, msg)
}

func temporarySSH(msg string) bool {
	msg = strings.ToLower(msg)
	if strings.Contains(msg, "host key") || strings.Contains(msg, "identification has changed") || strings.Contains(msg, "permission denied") {
		return false
	}
	for _, s := range []string{"connection refused", "connection reset", "connection closed",
		"connection timed out", "connection aborted", "connection to 127.0.0.1 closed", "broken pipe",
		"operation timed out", "network is unreachable", "no route to host"} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}

var validID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func (x *experiment) path() string { return "/var/tmp/reboot-" + x.marker }

// Only generated tokens, hexadecimal digests and durations enter the shell.
func (x *experiment) setup(sum string) string {
	return fmt.Sprintf(`set -eu
. /etc/os-release
test "$ID" = ubuntu && test "$VERSION_ID" = 24.04 || exit 1
test "$(uname -m)" = aarch64
uid=$(id -u)
test "$uid" != 0
umask 077
d=%s
mkdir "$d"
cd "$d"
cat >testprog
echo "%s  testprog" | sha256sum -c --status -
chmod 700 testprog
echo %s >marker
sync marker . ..
sudo -n systemd-run --quiet --collect --uid="$uid" --property=Type=exec -- "$d/testprog" steps -await-timeout=%dns "listen:$d/listen" "await:$d/release"
cat /proc/sys/kernel/random/boot_id`, x.path(), sum, x.marker, x.lifetime.Nanoseconds())
}

func (x *experiment) probe() string {
	return fmt.Sprintf(`timeout %.9fs bash -ec '
file=%s/listen
while test ! -f "$file"; do
    sleep 0.02
done
addr=$(cat "$file")
[[ "$addr" =~ ^127\.0\.0\.1:([0-9]+)$ ]]
reply=$(cat < /dev/tcp/127.0.0.1/${BASH_REMATCH[1]})
test "$reply" = "$file"
'`, x.request.Seconds(), x.path())
}

func (x *experiment) check(ctx context.Context) (string, error) {
	g, err := x.inspect(ctx)
	if err != nil {
		return "", err
	}
	script := fmt.Sprintf(`test -f %s/marker || exit 41
test "$(cat %s/marker)" = %s || exit 42
cat /proc/sys/kernel/random/boot_id`, x.path(), x.path(), x.marker)
	id, err := x.ssh(ctx, g, script, nil)
	if err == nil && !validID.MatchString(id) {
		return "", fmt.Errorf("invalid boot ID %q", id)
	}
	return id, err
}
