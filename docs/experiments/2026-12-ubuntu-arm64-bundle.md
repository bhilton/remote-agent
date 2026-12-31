# Ordinary acceptance on Ubuntu 24.04 ARM64

On 2026-12-16 the portable suite passed in a fresh Ubuntu guest without
Go or a checkout (QA-1, PLAT-1, [ADR 0022](../adr/0022-acceptance-harness.md)).
This exercises delivery from a different operating system and the full
ordinary suite on ARM64. Hosted ARM64 CI selects a subset for its
portable run.

## Observations

- Source revision printed by the suite and checked against the clean
  checkout: `e357ff42f2226220b751dc829d1dd5e92a82cfcf`.
- Host: macOS 27.3 ARM64, Go 1.27.5, Lima 2.3.1 with VZ in plain mode.
- Guest: Ubuntu 24.04.5 LTS, kernel `6.8.0-147-generic`, aarch64,
  two CPUs, 4 GiB memory and a 20 GiB disk. The test directory was on
  ext4. The user had a nonzero UID, Bash and tr, and no Go on PATH.
- Archive SHA-256 on both machines:
  `921dcf0bd81b113cdbcf62f2f537499f1189cc6ee5abf461d4b2eb968e08154a`.
  Compare each delivery with its own build.
- The host recorded exit status 0, empty stderr and a final `PASS` on
  stdout. Of 135 top-level tests, 132 passed and three skipped.
  `TestAgentDescribesItself`, `TestProcessOutlivesTheAgent` (REL-4)
  and `TestFileIsWrittenReadAndRemoved` each passed under both
  `dev` and `tls`. The harness created temporary credentials in the
  guest and started the agents itself.

| Skipped test | Reason |
| --- | --- |
| `TestFullDiskUpload` | No disposable full volume was supplied. |
| `TestUploadKeepsTheGroupOfAReplacedFile` | The account belonged to only one group. |
| `TestUploadToALinkKeepsTheGroupOfTheFileItLedTo` | The same account could not distinguish inherited from default group ownership. |

## Repeat the run

The counts above apply to the recorded revision. Today's
[portable Linux TLS cases](../../acceptance/modes_test.go) select process
groups so they can run without delegation. Check
[delegated cgroups](../../acceptance/bundle/README.md#linux-delegated-cgroup-tests)
separately.

### Prepare the guest

These commands use Bash on the host, GNU timeout and Lima's generated
SSH configuration. Lima is a local choice. A different environment can
deliver the [same bundle](../../acceptance/bundle/README.md) to an
isolated guest and collect the same observations.

Start in a clean checkout. Use a new VM name. Plain mode disables
host directory sharing and automatic application port forwarding.
Keep the default private network because some cases listen on every
interface. Verify the guest release, architecture, user, tools and
mounts before transferring anything. The template can select a newer
Ubuntu image over time.

```bash
set -eu
vm=acceptance-arm64
out=$(mktemp -d)
echo "$out"
git rev-parse HEAD >"$out/revision"
go run ./acceptance/bundle -target linux/arm64 -o "$out/suite.tar.gz"
limactl create --name="$vm" --vm-type=vz --plain --cpus=2 --memory=4 \
    --disk=20 --tty=false template:ubuntu-24.04
limactl start --timeout=5m "$vm"
guest=(ssh -T -F "$HOME/.lima/$vm/ssh.config" "lima-$vm")
timeout 30s "${guest[@]}" 'set -eu
    grep PRETTY_NAME /etc/os-release
    uname -mr
    test "$(id -u)" != 0
    command -v bash tr
    if command -v go; then exit 1; fi
    findmnt -no SOURCE,FSTYPE -T /var/tmp
    findmnt -rn -o FSTYPE | sort -u' >"$out/guest.txt"
cat "$out/guest.txt"
```

Continue in the same host shell. Use a private directory on the guest
disk and compare the archive hashes before extraction.

```bash
dir=$(timeout 30s "${guest[@]}" 'mktemp -d /var/tmp/suite.XXXXXXXX')
shasum -a 256 "$out/suite.tar.gz" >"$out/host.sha256"
timeout 60s "${guest[@]}" "cat > $dir/bundle.tar.gz && sha256sum $dir/bundle.tar.gz" \
    <"$out/suite.tar.gz" >"$out/guest.sha256"
test "$(cut -d' ' -f1 "$out/host.sha256")" = "$(cut -d' ' -f1 "$out/guest.sha256")"
timeout 60s "${guest[@]}" "set -eu
    mkdir $dir/suite
    tar -xzf $dir/bundle.tar.gz -C $dir/suite"
printf 'suite=%s/suite\n' "$dir"
```

For the [full-volume tests](2026-12-ubuntu-full-state.md#repeat), stop
here with the guest running. The printed assignment gives the path
inside the guest.

### Run the ordinary suite

Continue on the host. Clear the guest's optional test settings so
the run cannot inherit a request to fill storage or install a service.
Capture the SSH exit status directly because a pipeline can hide a
failure. A transport failure or host timeout leaves the run unverified.

```bash
rc=0
timeout -k 10s 12m "${guest[@]}" "set -eu
    unset REMOTE_AGENT_FULL_DISK REMOTE_AGENT_STATE_TMPFS REMOTE_AGENT_SYSTEMD
    unset REMOTE_AGENT_CGROUP REMOTE_AGENT_NO_DELEGATION
    exec $dir/suite/acceptance.test -test.v -test.timeout=10m" \
    >"$out/stdout.log" 2>"$out/stderr.log" || rc=$?
echo "$rc" >"$out/status"
limactl stop "$vm"
test "$rc" -eq 0
grep -Fx "acceptance revision $(cat "$out/revision")" "$out/stdout.log"
grep -c '^--- PASS:' "$out/stdout.log"
grep -B2 -- '--- SKIP:' "$out/stdout.log" || true
tail -1 "$out/stdout.log"
```

Check the named passes in both modes and account for every skip.
The suite used default infrastructure waits and no test filters.
A successful agent restart exercises REL-4 on the same boot. See the
[forced reboot](2026-12-ubuntu-rel2.md) for REL-2 and the
[non-return case](2026-12-ubuntu-nonreturn.md) for evidence retained
by the [host controller](../adr/0047-disruptive-reboot-controller.md).
