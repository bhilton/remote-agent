//go:build !acceptance_bundle

package acceptance

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bhilton/remote-agent/acceptance/limavm"
)

func (r *rescueRun) observeFault(ctx context.Context, mode, fault string) error {
	out, err := r.retrySSH(ctx, "fault_boot", r.rootScript(`. /etc/os-release
echo "$ID $VERSION_ID $(uname -m)"
cat /proc/sys/kernel/random/boot_id
findmnt -rn -M / -o UUID`))
	if err != nil {
		return err
	}
	f := strings.Fields(out)
	if len(f) != 5 || f[0] != "ubuntu" || f[1] != rescueRelease(mode) || f[2] != "aarch64" ||
		!limavm.ValidID.MatchString(f[3]) || slices.Contains(r.boots, f[3]) || f[4] != r.roots[mode] {
		return errors.New("unexpected fault guest or repeated boot")
	}
	r.kernel = f[3]
	r.boots = append(r.boots, r.kernel)
	if !r.record("fault_boot", map[string]any{"mode": mode, "fault": fault, "kernel_boot_id": r.kernel, "root_uuid": f[4], "release": f[1]}) {
		return r.result.evidenceErr
	}

	script := r.rootScript(r.faultSample(mode, fault))
	var refusal string
	for sample := range 2 {
		// Outwait RestartSec on the host, outside the SSH request deadline.
		if sample == 1 && !rebootPause(ctx, 6*time.Second) {
			return ctx.Err()
		}
		out, err := r.command(ctx, script, nil)
		if err != nil {
			return err
		}
		if err := r.checkRefusal(mode, fault, out); err != nil {
			return err
		}
		if sample == 0 && fault == "missing" {
			refusal, err = r.confirmMissingMount(ctx, mode)
			if err != nil {
				return err
			}
		}
	}
	// Check the second sample even after an unexpected reply. An accepted
	// start may have executed the agent, or only skipped its condition.
	if fault == "missing" && refusal != "Failed to start "+r.unit+": Unit srv-cache.mount not found." {
		r.result.classification = "inconclusive"
		return fmt.Errorf("missing mount refusal unconfirmed: %q", refusal)
	}
	return nil
}

// Without a mount unit, systemd can skip the service without a journal
// entry. Request one start to prove the dependency blocks it. Never retry.
func (r *rescueRun) confirmMissingMount(ctx context.Context, mode string) (string, error) {
	if !r.record("start_without_mount", map[string]any{"mode": mode, "unit": r.unit}) {
		return "", r.result.evidenceErr
	}
	out, err := r.command(ctx, r.rootScript(r.faultGuard(mode, "missing")+`
if msg=$(LC_ALL=C systemctl start "$u" 2>&1); then echo accepted; else echo "$msg"; fi`), nil)
	if err != nil {
		return "", err
	}
	r.record("mount_start_result", map[string]any{"mode": mode, "message": out})
	return out, r.result.evidenceErr
}

var refusalReason = map[string]string{
	"missing": "not-found",
	"wrong":   "unexpected filesystem UUID at /srv/cache",
	"ro":      "/srv/cache is read-only",
}

func (r *rescueRun) faultSample(mode, fault string) string {
	s := r.faultGuard(mode, fault) + fmt.Sprintf(`
cd "$b"
test -x remote-agent
echo '%s' | cmp - "$d/agent.json"
echo "%x  $f" | sha256sum -c --status -
`, rescueConfig(mode), sha256.Sum256(r.bootUnit))
	for _, file := range []string{"remote-agent", "agent.crt", "agent.key", "client-ca.crt"} {
		s += fmt.Sprintf("echo '%s  %s' | sha256sum -c --status -\n", r.d.sums[file], file)
	}
	s += fmt.Sprintf(`test "$(readlink -f "$w")" = "$f"
systemctl is-enabled --quiet "$u"
timeout 5 sh -c 'until systemctl is-active --quiet multi-user.target; do sleep 1; done' || :
show() { systemctl show "$u" -p "$1" --value; }
for prop in Requires After; do
 show "$prop" | tr ' ' '\n' | grep -Fxq srv-cache.mount
done
case "$(show ExecStart)" in *"argv[]=$b/remote-agent serve --config $d/agent.json ; "*) ;; *) exit 1 ;; esac
condition=$(show ExecCondition)
case "$condition" in *"argv[]=$f.d/verify-storage /srv/cache %s ; ignore_errors=no ; "*) ;; *) exit 1 ;; esac
for prop in ExecMainStartTimestampMonotonic MainPID NRestarts; do
 printf '%%s ' "$(show "$prop" || echo unknown)"
done
`, r.cacheUUID)
	if fault == "ro" {
		s += `expected=$(cat "/root/$u.hashes")
test -n "$expected"
hashes=$(` + stateHashes + `) || exit 0
if test "$hashes" != "$expected"; then echo changed; exit 0; fi
`
	} else {
		s += `if test -e "$d/state" || test -L "$d/state"; then echo changed; exit 0; fi
`
	}
	s += `printf 'unchanged '
systemctl is-active --quiet multi-user.target || exit 0
test "$(show ActiveState)" = inactive || exit 0
jobs=$(systemctl list-jobs --no-legend --no-pager "$u" srv-cache.mount) || exit 0
test -z "$jobs" || exit 0
`
	if fault == "missing" {
		return s + `systemctl show srv-cache.mount -p LoadState --value || true`
	}
	return s + fmt.Sprintf(`case "$condition" in *"code=exited ; status=1 }") ;; *) exit 0 ;; esac
journal=$(journalctl -b -u "$u" -o cat --no-pager) || exit 0
if echo "$journal" | grep -Fxq 'Storage verification failed: %s'; then echo '%s'; fi`, refusalReason[fault], refusalReason[fault])
}

func (r *rescueRun) checkRefusal(mode, fault, out string) error {
	names := []string{"start_monotonic", "pid", "restarts", "state", "reason"}
	fields := strings.SplitN(out, " ", len(names))
	backing := map[string]string{"missing": r.roots[mode], "wrong": r.spareUUID, "ro": r.cacheUUID}
	event := map[string]any{"mode": mode, "fault": fault, "kernel_boot_id": r.kernel, "backing_uuid": backing[fault]}
	for i, value := range fields {
		event[names[i]] = value
	}
	r.record("fault_sample", event)
	for _, v := range fields[:min(3, len(fields))] {
		if n, err := strconv.ParseUint(v, 10, 64); err == nil && n > 0 {
			r.result.classification = "failed"
			return fmt.Errorf("service executed or restarted: %s", out)
		}
	}
	if len(fields) >= 4 && fields[3] == "changed" {
		r.result.classification = "failed"
		return errors.New("state changed during storage fault")
	}
	if out != "0 0 0 unchanged "+refusalReason[fault] {
		r.result.classification = "inconclusive"
		return fmt.Errorf("incomplete storage refusal evidence: %q", out)
	}
	return r.result.evidenceErr
}
