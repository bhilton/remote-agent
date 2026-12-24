// Package limavm authenticates an exclusively assigned disposable Lima guest.
package limavm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

// Command starts with bounded diagnostics and pipe cleanup.
func Command(ctx context.Context, name string, args ...string) (*exec.Cmd, *capture, *capture) {
	cmd := exec.CommandContext(ctx, name, args...)
	out, diag := new(capture), new(capture)
	cmd.Stdout, cmd.Stderr = out, diag
	cmd.WaitDelay = 500 * time.Millisecond
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	return cmd, out, diag
}

// Guest keeps the original assignment and SSH trust across connections.
type Guest struct {
	Name        string
	guest       Instance
	pin, config string
}

// Instance describes the Lima endpoint for one connection.
type Instance struct {
	Name, Status, VMType, Arch, Dir, SSHAddress, SSHConfigFile string
	SSHLocalPort                                               int
	Config                                                     struct{ Plain bool }
	AdditionalDisks                                            []struct {
		Name   string
		Format *bool
	}
}

// ErrTransient indicates a temporarily unavailable guest.
var ErrTransient = errors.New("guest not ready")

// Inspect checks the assignment and resolves the current SSH port.
func (x *Guest) Inspect(ctx context.Context) (Instance, error) {
	g, err := x.list(ctx, false)
	if err == nil {
		err = checkSSH(g)
	}
	if err != nil && !errors.Is(err, ErrTransient) {
		return g, errors.Join(ErrTrust, err)
	}
	return g, err
}

// Stopped checks a provisioned guest before pinning its last SSH configuration
// or transferring its disk. An unreachable running guest is not stopped.
func (x *Guest) Stopped(ctx context.Context) (Instance, error) {
	g, err := x.list(ctx, true)
	if err != nil {
		return g, err
	}
	if g.Status != "Stopped" {
		return g, fmt.Errorf("expected stopped guest %s, got %s", x.Name, g.Status)
	}
	return g, checkProfile(g)
}

// Status checks the pinned assignment even when there is no SSH endpoint.
func (x *Guest) Status(ctx context.Context) (string, error) {
	if x.guest.Dir == "" || x.guest.Name != x.Name {
		return "", ErrTrust
	}
	g, err := x.list(ctx, true)
	if err != nil {
		if errors.Is(err, ErrTransient) {
			return "", err
		}
		return "", errors.Join(ErrTrust, err)
	}
	return g.Status, nil
}

func (x *Guest) list(ctx context.Context, offline bool) (Instance, error) {
	var g Instance
	cmd, out, diag := Command(ctx, "limactl", "list", "--format", "json", x.Name)
	err := cmd.Run()
	if ctx.Err() != nil {
		return g, fmt.Errorf("%w: list: %v", ErrTransient, ctx.Err())
	}
	if err != nil {
		if offline && temporarySSH(diag.String()) && out.String() == "" {
			return g, fmt.Errorf("%w: list: %v: %s", ErrTransient, err, diag)
		}
		return g, fmt.Errorf("list: %w: %s", err, diag)
	}
	if err := json.Unmarshal([]byte(out.String()), &g); err != nil {
		return g, err
	}
	if g.Name != x.Name || !filepath.IsAbs(g.Dir) || x.guest.Dir != "" && g.Dir != x.guest.Dir {
		return g, errors.New("instance assignment mismatch")
	}
	switch g.Status {
	case "Running", "Starting", "Stopping", "Stopped", "Broken":
		return g, nil
	default:
		return g, fmt.Errorf("unexpected status %q", g.Status)
	}
}

func checkSSH(g Instance) error {
	// Lima 2.3.1 also reports Broken while the host agent socket
	// is unavailable during restart. Never connect in this state.
	if g.Status != "Running" {
		return fmt.Errorf("%w: %s", ErrTransient, g.Status)
	}
	return checkProfile(g)
}

func checkProfile(g Instance) error {
	if g.VMType != "vz" || g.Arch != "aarch64" || !g.Config.Plain ||
		g.SSHAddress != "127.0.0.1" || g.SSHLocalPort < 1 || g.SSHLocalPort > 65535 || g.SSHConfigFile != filepath.Join(g.Dir, "ssh.config") {
		return errors.New("expected a plain VZ ARM64 instance with local SSH")
	}
	return nil
}

// Pin snapshots the original SSH key and configuration into a private directory.
func (x *Guest) Pin(g Instance, dir string) (string, error) {
	x.guest = g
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

func (x *Guest) connection(ctx context.Context, g Instance, args ...string) (*exec.Cmd, *capture, *capture) {
	alias := "lima-" + g.Name
	options := []string{"-T", "-F", x.config, "-p", strconv.Itoa(g.SSHLocalPort),
		"-o", "Hostname=127.0.0.1", "-o", "HostKeyAlias=" + alias, "-o", "StrictHostKeyChecking=yes",
		// A configured command can supply additional trusted keys even
		// when the known-hosts files are pinned.
		"-o", "KnownHostsCommand=none",
		"-o", "UserKnownHostsFile=" + strconv.Quote(x.pin), "-o", "GlobalKnownHostsFile=/dev/null",
		"-o", "UpdateHostKeys=no", "-o", "ControlPath=none", "-o", "ControlMaster=no", "-o", "BatchMode=yes",
		"-o", "HostKeyAlgorithms=ssh-ed25519", "-o", "VerifyHostKeyDNS=no"}
	return Command(ctx, "ssh", append(options, append(args, alias)...)...)
}

// ErrTrust indicates that SSH could not authenticate the assignment.
var ErrTrust = errors.New("SSH assignment uncertain")

// SSH executes one command on a new authenticated connection.
func (x *Guest) SSH(ctx context.Context, g Instance, script string, input io.Reader) (string, error) {
	cmd, out, diag := x.connection(ctx, g)
	cmd.Args = append(cmd.Args, script)
	cmd.Stdin = input
	err := cmd.Run()
	msg := diag.String()
	if ctx.Err() != nil && (err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() < 0) {
		return "", fmt.Errorf("%w: ssh: %v", ErrTransient, ctx.Err())
	}
	if err == nil {
		return strings.TrimSuffix(out.String(), "\n"), nil
	}
	return "", sshFailure(cmd, err, msg)
}

// SSH uses 255 for both authentication failures and ordinary disconnects.
// Only the latter allow another authenticated connection for cleanup.
func sshFailure(cmd *exec.Cmd, err error, msg string) error {
	if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 255 {
		if temporarySSH(msg) {
			return fmt.Errorf("%w: %s", ErrTransient, msg)
		}
		return fmt.Errorf("%w: %s", ErrTrust, msg)
	}
	return fmt.Errorf("ssh: %w: %s", err, msg)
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

// ValidID checks a Linux kernel boot UUID.
var ValidID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// Forward binds a private host socket to a guest loopback address.
// The returned function stops and reaps SSH before the socket is removed.
func (x *Guest) Forward(ctx context.Context, socket, address string, limit time.Duration) (func() error, error) {
	ready, cancelReady := context.WithTimeout(ctx, limit)
	defer cancelReady()
	g, err := x.Inspect(ready)
	if err != nil {
		return nil, err
	}
	tunnel, cancel := context.WithCancel(ctx)
	cmd, _, diag := x.connection(tunnel, g, "-N", "-o", "ExitOnForwardFailure=yes", "-L", socket+":"+address)
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	stop := func() error {
		cancel()
		err := <-done
		if err != nil && cmd.ProcessState.ExitCode() == 255 {
			return sshFailure(cmd, err, diag.String())
		}
		return nil
	}

	for {
		select {
		case err := <-done:
			cancel()
			if err == nil {
				return nil, errors.New("SSH forward ended before ready")
			}
			return nil, sshFailure(cmd, err, diag.String())
		case <-ready.Done():
			return nil, errors.Join(ready.Err(), stop())
		case <-time.After(20 * time.Millisecond):
			if info, err := os.Stat(socket); err == nil && info.Mode()&os.ModeSocket != 0 {
				return stop, nil
			}
		}
	}
}

// Probe asks a live testprog listener for its unique file path.
func Probe(path string, request time.Duration) string {
	return fmt.Sprintf(`timeout %.9fs bash -ec '
file=%s/listen
while test ! -f "$file"; do
    sleep 0.02
done
addr=$(cat "$file")
[[ "$addr" =~ ^127\.0\.0\.1:([0-9]+)$ ]]
reply=$(cat < /dev/tcp/127.0.0.1/${BASH_REMATCH[1]})
test "$reply" = "$file"
'`, request.Seconds(), path)
}
