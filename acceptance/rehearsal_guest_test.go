//go:build !acceptance_bundle

package acceptance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"regexp"
	"strings"

	"github.com/bhilton/remote-agent/acceptance/limavm"
)

func (r *rehearsal) command(ctx context.Context, script string, input io.Reader) (string, error) {
	if r.untrusted {
		return "", limavm.ErrTrust
	}
	attempt, cancel := context.WithTimeout(ctx, r.request)
	defer cancel()
	out, err := r.ssh(attempt, "set -eu\n"+script, input)
	if errors.Is(err, limavm.ErrTrust) {
		r.untrusted = true
	}
	if err == nil {
		err = attempt.Err()
	}
	return out, err
}

func (r *rehearsal) launch(ctx context.Context, d *delivery) (ListenFile, error) {
	var listen ListenFile
	boot, err := r.command(ctx, fmt.Sprintf(`. /etc/os-release
test "$ID" = ubuntu
test "$VERSION_ID" = 24.04
test "$(uname -m)" = aarch64
test "$(id -u)" != 0
umask 077
mkdir %s
cat /proc/sys/kernel/random/boot_id`, r.dir), nil)
	if err != nil {
		return listen, err
	}
	r.created = true
	if !limavm.ValidID.MatchString(boot) {
		return listen, errors.New("invalid kernel identity")
	}
	r.kernel = boot
	if !r.record("guest", map[string]any{"kernel_boot_id": boot}) {
		return listen, r.result.evidenceErr
	}
	_, err = r.command(ctx, fmt.Sprintf(`cd %s
umask 077
tar -xf -
echo "%s  remote-agent" | sha256sum -c --status -
echo "%s  testprog" | sha256sum -c --status -`, r.dir, d.sums["remote-agent"], d.sums["testprog"]), &d.archive)
	if err != nil {
		return listen, err
	}
	if r.requestReboot != nil {
		_, err = r.command(ctx, fmt.Sprintf(`cd %s
umask 077
echo %s > marker
sync remote-agent testprog agent.json agent.crt agent.key client-ca.crt marker . ..`, r.dir, r.marker), nil)
		if err != nil {
			return listen, err
		}
	}
	// The launch may succeed even if the connection dies before returning.
	r.launched = true
	out, err := r.command(ctx, r.startService()+"\n"+r.discoverService(), nil)
	if err != nil {
		return listen, err
	}
	return r.bindService(ctx, out)
}

func (r *rehearsal) startService() string {
	return fmt.Sprintf(`d=%s
sudo -n systemd-run --quiet --collect --unit=%s --description="$d" --uid="$(id -u)" --property=Type=exec --property=Restart=no --property=Delegate=yes --property=KillMode=process -- "$d/remote-agent" serve --config "$d/agent.json"`, r.dir, r.unit)
}

func (r *rehearsal) discoverService() string {
	return fmt.Sprintf(`d=%s
timeout %.9fs sh -ec 'while test ! -s "$1"; do sleep 0.05; done' sh "$d/state/agent/listen.json"
systemctl show %s -p InvocationID --value
cat "$d/state/agent/listen.json"`, r.dir, r.request.Seconds(), r.unit)
}

func serviceIdentity(out string) (ListenFile, string, error) {
	var listen ListenFile
	invocation, data, _ := strings.Cut(out, "\n")
	if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(invocation) || json.Unmarshal([]byte(data), &listen) != nil || listen.PID <= 0 || listen.StartedAt.IsZero() {
		return listen, "", errors.New("invalid unit or listen identity")
	}
	address, err := netip.ParseAddrPort(listen.Address)
	if err != nil || address.Addr().String() != "127.0.0.1" || address.Port() == 0 {
		return listen, "", errors.New("invalid guest listener")
	}
	return listen, invocation, nil
}

func (r *rehearsal) bindService(ctx context.Context, out string) (ListenFile, error) {
	listen, invocation, err := serviceIdentity(out)
	if err != nil {
		return listen, err
	}
	r.invocation, r.pid = invocation, listen.PID
	if r.confirmed {
		_, err = r.retrySSH(ctx, "binding", r.checkUnit())
	} else {
		_, err = r.command(ctx, r.checkUnit(), nil)
	}
	if err != nil {
		return listen, err
	}
	if !r.record("service", map[string]any{"listen": listen, "invocation": invocation}) {
		return listen, r.result.evidenceErr
	}
	return listen, nil
}

// Only generated paths, validated identifiers and numbers enter the shell.
// A lost launch reply leaves the unique description as the ownership check.
func (r *rehearsal) checkUnit() string {
	script := fmt.Sprintf(`unit=%s
properties=$(systemctl show "$unit" -p Description -p Delegate -p ActiveState -p MainPID -p InvocationID)
check() { printf '%%s\n' "$properties" | grep -Fxq "$1"; }
check Description=%s
`, r.unit, r.dir)
	if r.invocation != "" {
		script += fmt.Sprintf(`check Delegate=yes
check ActiveState=active
check MainPID=%d
check InvocationID=%s
`, r.pid, r.invocation)
	}
	return script
}

func (r *rehearsal) release(ctx context.Context) error {
	_, err := r.command(ctx, "cd "+r.dir+"\ntouch release\ntest -f release", nil)
	r.releaseNeeded = err != nil
	r.record("release", map[string]any{"error": diagnostic(err)})
	return errors.Join(err, r.result.evidenceErr)
}

func (r *rehearsal) clean(ctx context.Context, success bool) (err error) {
	removed, stopped, credentialsGone := false, false, false
	defer func() {
		r.record("cleanup", map[string]any{"unit": r.unit, "directory": r.dir, "directory_removed": removed, "unit_stopped": stopped, "credentials_removed": credentialsGone, "assignment_lost": r.untrusted, "error": diagnostic(err)})
	}()
	if !r.created || (r.disrupted && !r.confirmed) {
		return nil
	}
	if r.releaseNeeded {
		err = r.release(ctx)
	}
	if r.launched {
		script := r.checkUnit()
		if success {
			// A finished record can precede the runner's exit. Never remove its
			// state until the agent is the only process in the service cgroup.
			script += fmt.Sprintf(`group=$(systemctl show "$unit" -p ControlGroup --value)
test -n "$group"
timeout %.9fs sh -ec 'while test "$(cat "$1")" != "$2"; do sleep 0.05; done' sh "/sys/fs/cgroup$group/cgroup.procs" %d
`, r.request.Seconds(), r.pid)
		}
		script += `sudo -n systemctl stop "$unit"`
		if success {
			// cgroup.procs omits nested command groups. After stop the
			// recursive populated flag must clear before state can go away.
			script += fmt.Sprintf(`
timeout %.9fs sh -eu -c '%s' sh "/sys/fs/cgroup$group"`, r.request.Seconds(), bootDrain)
		}
		_, stopErr := r.command(ctx, script, nil)
		stopped = stopErr == nil
		err = errors.Join(err, stopErr)
	}
	_, e := r.command(ctx, "cd "+r.dir+"\nrm -f agent.key agent.crt client-ca.crt", nil)
	credentialsGone = e == nil
	err = errors.Join(err, e)
	if success && err == nil && r.result.evidenceErr == nil {
		_, err = r.command(ctx, "rm -rf -- "+r.dir, nil)
		removed = err == nil
	}
	return err
}
