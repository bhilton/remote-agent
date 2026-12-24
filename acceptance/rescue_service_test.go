//go:build !acceptance_bundle

package acceptance

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/bhilton/remote-agent/acceptance/limavm"
	"github.com/bhilton/remote-agent/client"
)

type rescueStorage struct {
	cacheUUID string
	spareUUID string
	fstabSHA  string
	roots     map[string]string
	boots     []string
	savedSHA  string
}

func rescueRelease(mode string) string {
	return map[string]string{client.BootModeNormal: "24.04", client.BootModeRecovery: "26.04"}[mode]
}

// A mount path alone can silently resolve to an empty OS directory.
// Each guest's root carries the expected UUID independently of the cache.
func (r *rescueRun) checkRoot(ctx context.Context, mode string) error {
	script := `. /etc/os-release
test "$(stat -c %u /root/qualification-cache)" = 0
test "$(stat -c %u /srv/cache)" = 0
echo "$ID $VERSION_ID $(uname -m)"
cat /proc/sys/kernel/random/boot_id
findmnt -rn -M / -o UUID
cat /root/qualification-cache
findmnt -rn -M /srv/cache -o UUID,FSTYPE,OPTIONS`
	if r.cacheUUID != "" {
		script += "\ncat \"${d%/*}/marker\""
	}
	out, err := r.retrySSH(ctx, "storage", r.rootScript(script))
	if err != nil {
		return err
	}
	fields := strings.Fields(out)
	if len(fields) < 9 {
		return errors.New("incomplete guest storage observation")
	}
	release := rescueRelease(mode)
	boot, root, want, cache := fields[3], fields[4], fields[5], fields[6]
	if fields[0] != "ubuntu" || fields[1] != release || fields[2] != "aarch64" || !limavm.ValidID.MatchString(boot) || slices.Contains(r.boots, boot) {
		return errors.New("unexpected guest OS or repeated kernel boot")
	}
	if !limavm.ValidID.MatchString(root) || !limavm.ValidID.MatchString(cache) || root == cache || cache != want || fields[7] != "ext4" || !slices.Contains(strings.Split(fields[8], ","), "rw") {
		return errors.New("unexpected root or cache mount")
	}
	if r.cacheUUID == "" {
		if mode != client.BootModeNormal || len(fields) != 9 {
			return errors.New("expected normal guest first")
		}
		r.roots = make(map[string]string)
	} else if cache != r.cacheUUID || len(fields) != 10 || fields[9] != r.marker {
		return errors.New("cache identity or run marker changed")
	}
	for role, uuid := range r.roots {
		if (role == mode) != (uuid == root) {
			return errors.New("guest root changed or shared across environments")
		}
	}
	r.kernel, r.cacheUUID, r.roots[mode] = boot, cache, root
	r.boots = append(r.boots, boot)
	r.record("storage", map[string]any{"mode": mode, "target": r.target, "kernel_boot_id": boot, "root_uuid": root, "cache_uuid": cache, "release": release})
	return r.result.evidenceErr
}

// The host supplies only generated names, validated UUIDs and a random token.
// Recheck the mount in the same shell as every state change.
func (r *rescueRun) cacheGuard() string {
	return fmt.Sprintf(`b=${d%%/*}
test "$(findmnt -rn -M /srv/cache -o UUID)" = %s
test "$(cat /proc/sys/kernel/random/boot_id)" = %s
test "$(cat "$b/marker")" = %s
`, r.cacheUUID, r.kernel, r.marker)
}

func rescueConfig(mode string) string {
	return fmt.Sprintf(`{"listen":"127.0.0.1:0","boot_mode":"%s","state_dir":"state","tls":{"certificate":"../agent.crt","private_key":"../agent.key","client_ca":"../client-ca.crt"}}`, mode)
}

func (r *rescueRun) install(ctx context.Context, mode string) error {
	if !r.record("enable_service", map[string]any{
		"mode": mode, "unit": r.unit, "directory": r.dir,
		"verifier_sha256": fmt.Sprintf("%x", sha256.Sum256(r.verifier)),
	}) {
		return r.result.evidenceErr
	}
	if mode == client.BootModeNormal {
		// A parent mount can hide the expected UUID. Run the trusted verifier
		// before writing the first marker, reserving stdin for the archive.
		script := fmt.Sprintf(`umask 077
test "$(cat /proc/sys/kernel/random/boot_id)" = %s
(
set -- /srv/cache %s
%s
) </dev/null
mkdir "${d%%/*}"
cd "${d%%/*}"
echo %s >marker
tar -xpf - --no-same-owner
`, r.kernel, r.cacheUUID, r.verifier, r.marker)
		if _, err := r.command(ctx, r.rootScript(script), &r.d.archive); err != nil {
			return err
		}
	}
	script := r.cacheGuard() + "cd \"$b\"\n" + r.d.verifyFiles() + fmt.Sprintf(`umask 077
test "$(systemctl show -p LoadState --value "$u")" = not-found
for path in "$f" "$f.d" "$w"; do test ! -e "$path" && test ! -L "$path" || exit 1; done
set -C
mkdir "$d"
echo '%s' >"$d/agent.json"
head -c %d >"$d/unit"
echo "%x  $d/unit" | sha256sum -c --status -
mkdir "$f.d"
cat >"$f.d/verify-storage"
%s
chmod 700 "$f.d/verify-storage"
cat >"$d/override" <<OVERRIDE
[Unit]
Requires=srv-cache.mount
After=srv-cache.mount
[Service]
ExecCondition=$f.d/verify-storage /srv/cache %s
ExecStart=
ExecStart=$b/remote-agent serve --config $d/agent.json
OVERRIDE
cat "$d/override" >"$f.d/override.conf"
cat "$d/unit" >"$f"
systemctl daemon-reload
systemctl enable "$u"
test "$(systemctl show -p ActiveState --value "$u")" = inactive
sync`, rescueConfig(mode), len(r.bootUnit), sha256.Sum256(r.bootUnit), verifierCheck(r.verifier), r.cacheUUID)
	// Deliver the trusted verifier directly to the OS, outside the volume it checks.
	_, err := r.command(ctx, r.rootScript(script), io.MultiReader(bytes.NewReader(r.bootUnit), bytes.NewReader(r.verifier)))
	return err
}

// The listener check verifies the process, invocation and effective unit
// settings. Bind that process to the executable and configuration as well.
func (r *rescueRun) verifyService(ctx context.Context, mode string) error {
	script := r.cacheGuard() + "cd \"$b\"\n" + r.d.verifyFiles() + fmt.Sprintf(`p=/proc/%d
echo '%s' | cmp - "$d/agent.json"
echo "%x  $f" | sha256sum -c --status -
%s
condition=$(systemctl show "$u" -p ExecCondition --value)
case "$condition" in
 *"argv[]=$f.d/verify-storage /srv/cache %s ; ignore_errors=no ; "*"code=exited ; status=0 }") ;;
 *) echo "unexpected ExecCondition: $condition" >&2; exit 1 ;;
esac
printf '%%s\0' "$b/remote-agent" serve --config "$d/agent.json" | cmp - "$p/cmdline"
for prop in Requires After; do
 systemctl show "$u" -p "$prop" --value | tr ' ' '\n' | grep -Fxq srv-cache.mount
done
readlink "$p/exe"
sha256sum "$p/exe"`, r.pid, rescueConfig(mode), sha256.Sum256(r.bootUnit), verifierCheck(r.verifier), r.cacheUUID)
	out, err := r.command(ctx, r.rootScript(script), nil)
	if err != nil {
		return err
	}
	exe, sum, _ := strings.Cut(out, "\n")
	hash, _, _ := strings.Cut(sum, " ")
	if exe != r.base+"/remote-agent" || hash != r.d.sums["remote-agent"] {
		r.result.classification = "failed"
		return errors.New("unexpected running executable or digest")
	}
	r.record("executable", map[string]any{"mode": mode, "path": exe, "sha256": hash})
	return r.result.evidenceErr
}

const stopAndDrain = `systemctl stop "$u"
test "$(systemctl show -p MainPID --value "$u")" = 0
timeout 5 sh -eu -c '` + bootDrain + `' sh "/sys/fs/cgroup/system.slice/$u"
`

// Reject untrusted path components before passing a process ID to a shell.
var rescueSHA256 = regexp.MustCompile(`^[0-9a-f]{64}$`)
var rescueProcessID = regexp.MustCompile(`^[A-Za-z0-9]+$`)

func (r *rescueRun) damage(ctx context.Context, id string) (string, string, error) {
	if !rescueProcessID.MatchString(id) {
		return "", "", errors.New("unsafe process ID")
	}
	if !r.record("remove_request", map[string]any{"process_id": id}) {
		return "", "", r.result.evidenceErr
	}
	log := r.dir + "/state/agent/log/agent-000001.log"
	script := r.cacheGuard() + stopAndDrain + fmt.Sprintf(`test -s "%s"
mv "$d/state/processes/%s/request.json" "$d/saved"
sha256sum "$d/saved" "%s"
systemctl start "$u"`, log, id, log)
	out, err := r.command(ctx, r.rootScript(script), nil)
	if err != nil {
		return "", "", err
	}
	fields := strings.Fields(out)
	if len(fields) != 4 || len(fields[0]) != 64 || len(fields[2]) != 64 {
		return "", "", errors.New("missing request or log digest")
	}
	r.savedSHA = fields[0]
	return log, fields[2], nil
}

func (r *rescueRun) repair(ctx context.Context, id string) error {
	if !rescueProcessID.MatchString(id) || !rescueSHA256.MatchString(r.savedSHA) {
		return errors.New("invalid repair identity")
	}
	if !r.record("restore_request", map[string]any{"process_id": id}) {
		return r.result.evidenceErr
	}
	script := r.cacheGuard() + stopAndDrain + fmt.Sprintf(`echo "%s  $d/saved" | sha256sum -c --status -
dest="$d/state/processes/%s/request.json"
test ! -e "$dest"
test ! -L "$dest"
mv "$d/saved" "$dest"
systemctl start "$u"`, r.savedSHA, id)
	_, err := r.command(ctx, r.rootScript(script), nil)
	return err
}

func (r *rescueRun) cleanupService(ctx context.Context, mode string) error {
	if !r.record("remove_service", map[string]any{"mode": mode, "unit": r.unit}) {
		return r.result.evidenceErr
	}
	r.created = true
	if err := r.cleanBootUnitWithGuard(ctx, r.cacheGuard(), r.verifier); err != nil {
		return err
	}
	if mode == client.BootModeRecovery {
		// The normal visit must leave the shared evidence for this last boot.
		_, err := r.command(ctx, r.rootScript(r.cacheGuard()+`test ! -e "$b/normal"
rm -r "$b"`), nil)
		return err
	}
	return nil
}
