package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"

	"github.com/bhilton/remote-agent/acceptance/limavm"
)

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

func (x *experiment) check(ctx context.Context) (string, error) {
	g, err := x.vm.Inspect(ctx)
	if err != nil {
		return "", err
	}
	script := fmt.Sprintf(`test -f %s/marker || exit 41
test "$(cat %s/marker)" = %s || exit 42
cat /proc/sys/kernel/random/boot_id`, x.path(), x.path(), x.marker)
	id, err := x.vm.SSH(ctx, g, script, nil)
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		switch exit.ExitCode() {
		case 41:
			return "", fmt.Errorf("%w: marker missing", inconclusive)
		case 42:
			return "", errors.New("marker mismatch")
		}
	}
	if err == nil && !limavm.ValidID.MatchString(id) {
		return "", fmt.Errorf("invalid boot ID %q", id)
	}
	return id, err
}
