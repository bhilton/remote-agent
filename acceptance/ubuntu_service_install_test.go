//go:build !acceptance_bundle

package acceptance

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bhilton/remote-agent/acceptance/limavm"
)

func shippedBootUnit(bundle string) ([]byte, error) {
	want, err := os.ReadFile(filepath.Join(contractRoot, servicePath))
	if err != nil {
		return nil, err
	}
	data, err := bundleFile(bundle, servicePath)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || !bytes.Equal(data, want) {
		return nil, errors.New("bundled service differs from checkout")
	}
	return data, nil
}

// Only generated names enter these scripts. The service runs as root, so
// even its temporary binary and override must be protected from writes.
func (r *rehearsal) rootScript(script string) string {
	return fmt.Sprintf("sudo -n sh -eu -c 'd=%s\nu=%s\nf=/etc/systemd/system/$u\nw=/etc/systemd/system/multi-user.target.wants/$u\n%s'", r.dir, r.unit, strings.ReplaceAll(script, "'", "'\\''"))
}

func (r *rehearsal) installBootUnit(ctx context.Context, d *delivery) error {
	kernel, err := r.command(ctx, r.rootScript(`. /etc/os-release
test "$ID:$VERSION_ID:$(uname -m)" = ubuntu:24.04:aarch64
test "$(systemctl show -p LoadState --value "$u")" = not-found
for path in "$f" "$f.d" "$w"; do test ! -e "$path" && test ! -L "$path" || exit 1; done
mkdir -m 711 "$d"
cat /proc/sys/kernel/random/boot_id`), nil)
	if err != nil {
		return err
	}
	r.created = true
	if !limavm.ValidID.MatchString(kernel) {
		return errors.New("invalid guest boot identity")
	}
	r.kernel = kernel
	// The unprivileged continuity probe needs only this public marker.
	script := fmt.Sprintf(`cd "$d"
echo %s >marker
chmod 644 marker
tar -xpf - --no-same-owner
`, r.marker) + d.verifyFiles()
	if _, err = r.command(ctx, r.rootScript(script), &d.archive); err != nil {
		return err
	}
	unitSum := fmt.Sprintf("%x", sha256.Sum256(r.bootUnit))
	if !r.record("install", map[string]any{"kernel_boot_id": kernel, "unit_sha256": unitSum}) {
		return r.result.evidenceErr
	}
	_, err = r.command(ctx, r.rootScript(fmt.Sprintf(`set -C
cat >"$d/unit"
echo "%s  $d/unit" | sha256sum -c --status -
printf "[Service]\\nExecStart=\\nExecStart=%%s/remote-agent serve --config %%s/agent.json\\n" "$d" "$d" >"$d/override"
mkdir "$f.d"
cat "$d/override" >"$f.d/override.conf"
cat "$d/unit" >"$f"
systemctl daemon-reload
systemctl enable --now "$u"`, unitSum)), bytes.NewReader(r.bootUnit))
	return err
}

// An inactive unit may have lost its cgroup. Verify absence by listing
// its parent so a failed read cannot be mistaken for an empty group.
const bootDrain = `
while :; do
 if state=$(grep "^populated " "$1/cgroup.events" 2>/dev/null); then
  case "$state" in
   "populated 0") exit 0 ;;
   "populated 1") sleep 0.1 ;;
   *) exit 1 ;;
  esac
 else
  groups=$(ls -1A "${1%/*}")
  if echo "$groups" | grep -Fxq "${1##*/}"; then exit 1; else test "$?" = 1; fi
  exit 0
 fi
done`

func (r *rehearsal) cleanBootUnit(ctx context.Context) error {
	return r.cleanBootUnitWithGuard(ctx, "", nil)
}

func verifierCheck(verifier []byte) string {
	return fmt.Sprintf(`echo "%x  $f.d/verify-storage" | sha256sum -c --status -`, sha256.Sum256(verifier))
}

// A previous SSH connection cannot establish which boot owns the cache
// when this command runs. Check the assignment before any mutation.
func (r *rehearsal) cleanBootUnitWithGuard(ctx context.Context, guard string, verifier []byte) error {
	if !r.created {
		return nil
	}
	if r.untrusted || r.disrupted && !r.confirmed {
		return errors.New("unsafe cleanup, private installation remains")
	}
	var removeVerifier string
	if len(verifier) > 0 {
		guard += verifierCheck(verifier) + "\n"
		removeVerifier = " rm \"$f.d/verify-storage\"\n"
	}
	_, err := r.command(ctx, r.rootScript(guard+`if test -e "$f"; then
 cmp "$f" "$d/unit"
 cmp "$f.d/override.conf" "$d/override"
 group=$(systemctl show -p ControlGroup --value "$u")
 test -z "$group" || test "$group" = "/system.slice/$u" || exit 1
 systemctl disable --now "$u"
 test "$(systemctl show -p MainPID --value "$u")" = 0
 # KillMode=process leaves runners outside the stop request. Before
 # removing their directory require even an ambiguous submission to drain.
 timeout 5 sh -eu -c '`+bootDrain+`' sh "/sys/fs/cgroup/system.slice/$u"
 test ! -L "$w"
 rm "$f"
fi
if test -d "$f.d"; then
 if test -e "$f.d/override.conf"; then
  cmp "$f.d/override.conf" "$d/override"
  rm "$f.d/override.conf"
 fi
`+removeVerifier+` rmdir "$f.d"
fi
systemctl daemon-reload
test "$(systemctl show -p LoadState --value "$u")" = not-found
rm -r "$d"`), nil)
	return err
}

// SSH can return before the unit is running. A stale listen file alone
// cannot establish readiness, even when a PID is reused across boots.
func (r *rehearsal) bootListener(ctx context.Context) (ListenFile, error) {
	script := r.rootScript(`pid=$(systemctl show "$u" -p MainPID --value)
if test "$pid" = 0 || ! test -s "$d/state/agent/listen.json" ||
 ! lslocks -n -r -o PID,TYPE,MODE,PATH | grep -Fxq "$pid FLOCK WRITE $d/state/agent/agent.lock"; then
 echo pending
 exit 0
fi
ss -H -ltnp | awk -v pid="$pid" 'BEGIN {printf "%s",pid} index($0,"pid=" pid ",") {printf " %s",$4} END {print ""}'
systemctl show "$u" -p InvocationID --value
cat "$d/state/agent/listen.json"`)
	var listen ListenFile
	var inv string
	for {
		out, err := r.retrySSH(ctx, "discovery", script)
		if err != nil {
			return ListenFile{}, err
		}
		if out != "pending" {
			row, identity, _ := strings.Cut(out, "\n")
			pid, addresses, _ := strings.Cut(row, " ")
			listen, inv, err = serviceIdentity(identity)
			if err != nil {
				return ListenFile{}, err
			}
			if pid == strconv.Itoa(listen.PID) && slices.Contains(strings.Fields(addresses), listen.Address) {
				break
			}
		}
		if !r.record("waiting_for_service", map[string]any{"unit": r.unit}) {
			return ListenFile{}, r.result.evidenceErr
		}
		if !rebootPause(ctx, time.Second) {
			return ListenFile{}, ctx.Err()
		}
	}
	if inv == r.invocation {
		return ListenFile{}, errors.New("service invocation did not change")
	}
	r.invocation, r.pid = inv, listen.PID
	if err := r.verifyBootUnit(ctx); err != nil {
		return ListenFile{}, err
	}
	if !r.record("service", map[string]any{"listen": listen, "invocation": inv, "lock_owner": r.pid, "enabled": true}) {
		return ListenFile{}, r.result.evidenceErr
	}
	return listen, nil
}

func (r *rehearsal) verifyBootUnit(ctx context.Context) error {
	_, err := r.retrySSH(ctx, "unit", r.rootScript(fmt.Sprintf(`cmp "$f" "$d/unit"
cmp "$f.d/override.conf" "$d/override"
test "$(readlink -f "$w")" = "$f"
props=$(systemctl show "$u" -p ControlGroup -p FragmentPath -p DropInPaths -p User -p Delegate -p KillMode -p Restart -p RestartUSec -p UnitFileState -p MainPID -p InvocationID -p ActiveState)
for setting in ControlGroup="/system.slice/$u" FragmentPath="$f" DropInPaths="$f.d/override.conf" User=root Delegate=yes KillMode=process Restart=on-failure RestartUSec=5s UnitFileState=enabled ActiveState=active MainPID=%d InvocationID=%s; do
 echo "$props" | grep -Fxq "$setting" || { echo "missing $setting" >&2; exit 1; }
done
lslocks -n -r -o PID,TYPE,MODE,PATH | grep -Fxq "%d FLOCK WRITE $d/state/agent/agent.lock"`, r.pid, r.invocation, r.pid)))
	return err
}
