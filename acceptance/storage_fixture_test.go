//go:build !acceptance_bundle

package acceptance

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/bhilton/remote-agent/acceptance/limavm"
)

// The two OS roots have independent fstab baselines but must agree on both disks.
func (r *rescueRun) prepareFaults(ctx context.Context, mode string) error {
	out, err := r.command(ctx, r.rootScript(`cat /root/qualification-substitute
sha256sum /root/qualification-fstab`), nil)
	if err != nil {
		return err
	}
	fields := strings.Fields(out)
	if len(fields) != 3 || !limavm.ValidID.MatchString(fields[0]) || fields[0] == r.cacheUUID ||
		fields[0] == r.roots[mode] || r.spareUUID != "" && fields[0] != r.spareUUID ||
		!rescueSHA256.MatchString(fields[1]) {
		return errors.New("invalid storage fixture assignment")
	}
	r.spareUUID, r.fstabSHA = fields[0], fields[1]
	return r.decoys(ctx, mode, "prepare", `mkdir "$dest" "$sub"
cp "$b/marker" "$b/remote-agent" "$b/agent.crt" "$b/agent.key" "$b/client-ca.crt" "$dest/"
cp "$d/agent.json" "$sub/"`)
}

func (r *rescueRun) removeDecoys(ctx context.Context, mode string) error {
	return r.decoys(ctx, mode, "remove", `test ! -L "$dest"
test ! -L "$sub"
cmp "$b/marker" "$dest/marker"
rm "$sub/agent.json"
rmdir "$sub"
rm "$dest/marker" "$dest/remote-agent" "$dest/agent.crt" "$dest/agent.key" "$dest/client-ca.crt"
rmdir "$dest"`)
}

// A nonrecursive bind exposes the underlying OS directory without detaching
// the real cache. Keep both temporary mounts private to this shell.
func (r *rescueRun) decoys(ctx context.Context, mode, action, body string) error {
	if !r.record(action+"_decoys", map[string]any{"mode": mode, "substitute": r.spareUUID, "baseline_sha256": r.fstabSHA}) {
		return r.result.evidenceErr
	}
	script := r.faultGuard(mode, "") + `export b d f
unshare --mount --propagation private sh -eu <<'GUEST'
umask 077
decoy() {
dest=$1/${b##*/}
sub=$dest/${d##*/}
` + body + fmt.Sprintf(`
}
tmp=$(mktemp -d /run/storage.XXXXXXXX)
mount --bind /srv "$tmp"
test ! -L "$tmp/cache"
test "$(findmnt -rn -T "$tmp/cache" -o UUID)" = %s
decoy "$tmp/cache"
umount "$tmp"
mount -t ext4 -U %s "$tmp"
"$f.d/verify-storage" "$tmp" %s
decoy "$tmp"
umount "$tmp"
rmdir "$tmp"
GUEST
sync`, r.roots[mode], r.spareUUID, r.spareUUID)
	_, err := r.command(ctx, r.rootScript(script), nil)
	return err
}

func (r *rescueRun) fstabLine(fault string) string {
	uuid, options := r.cacheUUID, "defaults,nofail"
	switch fault {
	case "missing":
		return ""
	case "wrong":
		uuid = r.spareUUID
	case "ro":
		options = "ro,nofail"
	case "":
	default:
		panic("unknown storage fault")
	}
	return fmt.Sprintf("UUID=%s /srv/cache ext4 %s 0 2", uuid, options)
}

func (r *rescueRun) fstabSource(fault string) string {
	s := "cat /root/qualification-fstab\n"
	if line := r.fstabLine(fault); line != "" {
		s += "echo '" + line + "'\n"
	}
	return "{\n" + s + "}"
}

func (r *rescueRun) fstabCheck(fault string) string {
	return fmt.Sprintf(`for path in /etc/fstab /root/qualification-fstab /root/qualification-cache /root/qualification-substitute; do
    test -f "$path"
    test ! -L "$path"
    test "$(stat -c %%u "$path")" = 0
done
test "$(cat /root/qualification-cache)" = %s
test "$(cat /root/qualification-substitute)" = %s
echo "%s  /root/qualification-fstab" | sha256sum -c --status -
test "$(tail -c1 /root/qualification-fstab | wc -l)" -eq 1
test "$(grep -Fc /srv/cache /root/qualification-fstab)" = 0
%s | cmp - /etc/fstab
`, r.cacheUUID, r.spareUUID, r.fstabSHA, r.fstabSource(fault))
}

// The same marker exists on each decoy. Establish the backing filesystem
// independently in the command that observes or changes the fixture.
func (r *rescueRun) faultGuard(mode, fault string) string {
	s := r.fstabCheck(fault) + fmt.Sprintf(`b=${d%%/*}
test "$(cat /proc/sys/kernel/random/boot_id)" = %s
test "$(findmnt -rn -M / -o UUID)" = %s
%s
`, r.kernel, r.roots[mode], verifierCheck(r.verifier))
	switch fault {
	case "missing":
		s += `test "$(findmnt -rn -T /srv/cache -o TARGET)" = /`
	case "ro":
		s += `test "$(findmnt -rn -M /srv/cache -O ro -o UUID)" = ` + r.cacheUUID
	case "wrong":
		s += `"$f.d/verify-storage" /srv/cache ` + r.spareUUID
	case "":
		s += `"$f.d/verify-storage" /srv/cache ` + r.cacheUUID
	}
	return s + "\ntest \"$(cat \"$b/marker\")\" = " + r.marker + "\n"
}

const stateHashes = `bash -eo pipefail -c 'cd "$1"; find state -type f -exec sha256sum {} + | LC_ALL=C sort' sh "$d"`

func (r *rescueRun) injectFault(ctx context.Context, mode, fault string) error {
	return r.changeMount(ctx, mode, "", fault)
}

func (r *rescueRun) restoreFault(ctx context.Context, mode, fault string) error {
	return r.changeMount(ctx, mode, fault, "")
}

func (r *rescueRun) changeMount(ctx context.Context, mode, from, to string) error {
	if !r.record("change_mount", map[string]any{"mode": mode, "from": from, "to": to, "boot": r.kernel}) {
		return r.result.evidenceErr
	}
	s := r.faultGuard(mode, from)
	if from == "" {
		s += stopAndDrain
	}
	if to == "ro" {
		s += "(set -C; " + stateHashes + " > /root/$u.hashes)\ntest -s /root/$u.hashes\n"
	}
	// Draining may take seconds. Recheck the complete file just before rename.
	s += `tmp=$(mktemp /etc/fstab.XXXXXXXX)
trap 'rm -f "$tmp"' EXIT
cp -p /etc/fstab "$tmp"
` + r.fstabSource(to) + " >\"$tmp\"\n" + r.fstabCheck(from) + `mv -T "$tmp" /etc/fstab
`
	if from == "ro" {
		s += "rm /root/$u.hashes\n"
	}
	_, err := r.command(ctx, r.rootScript(s+"sync"), nil)
	return err
}
