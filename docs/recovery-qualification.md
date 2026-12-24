# Qualify recovery with two Ubuntu guests

Use this opt-in host test for the [independent state layout](recovery.md).
It starts and stops two **disposable** virtual machines, installs root
services and removes a test request to exercise recovery. The controller
keeps evidence outside both guests. The test does not format disks,
reimage a guest or test firmware fallback.

## Prepare once

Use an ARM64 Mac with Lima 2.3.1 and VZ. Reserve both guests and the
cache for this test alone. Do not run any other manager or reuse an
ordinary development guest. Keep the Lima home private, separate from
the checkout and available for the entire run.

```sh
export LIMA_HOME="$(mktemp -d /private/tmp/rescue.XXXXXX)"
limactl disk create cache --size 1GiB --format raw
```

Prepare two YAML files named `normal.yaml` and `rescue.yaml`. Use the
[verified ARM64 images and digests](experiments/2026-12-recovery-roots.md#repeat-the-storage-probe)
for Ubuntu 24.04 and 26.04 respectively. Replace the two placeholders
in each file.

```yaml
images:
- location: "<image URL>"
  arch: aarch64
  digest: "sha256:<digest>"
vmType: vz
arch: aarch64
cpus: 2
memory: 2GiB
disk: 10GiB
plain: true
mounts: []
ssh:
  loadDotSSHPubKeys: false
additionalDisks:
- name: cache
  format: false
```

1. Run `limactl create -y normal.yaml` and `limactl create -y rescue.yaml`.
   Boot only normal with `limactl start -y normal`. Use
   `limactl shell --workdir=/ normal` to enter the guest.
2. Inspect `lsblk -f` and `findmnt /`. Identify the new blank 1 GiB
   disk independently of the boot disk and provisioning media.
   Format only that new disk as ext4, once. Record its filesystem UUID
   on the host. Stop if the identity or contents are uncertain.
3. In each guest, provision the following as root. Set `uuid` to the
   recorded cache UUID after verifying it against `lsblk -f`. Use a
   fresh mount directory and a single fstab entry. Allow only root to write to
   the cache mount directory because the service loads executable code from it.

   ```sh
   mkdir /srv/cache
   printf 'UUID=%s /srv/cache ext4 defaults,nofail 0 2\n' "$uuid" >> /etc/fstab
   systemctl daemon-reload
   mount /srv/cache
   findmnt -M /srv/cache -o SOURCE,UUID,FSTYPE,OPTIONS
   printf '%s\n' "$uuid" > /root/qualification-cache
   ```

4. Stop normal with `limactl stop normal`. Check `limactl list` and
   `limactl disk list` for stopped guests and an unused cache before
   every handoff. Start rescue and repeat the mount setup without
   formatting. The [first rescue boot](experiments/2026-12-recovery-roots.md#first-boot-of-ubuntu-2604)
   can encounter a network timeout. Inspect failed units and keep this
   provisioning observation separate from the qualification.
5. Boot each guest again in turn. Check `systemctl --failed`,
   `systemctl is-active multi-user.target srv-cache.mount`, the exact
   mount and the expected Ubuntu release. Verify each guest's Lima SSH
   host pin through trusted provisioning. Leave both machines stopped.
   Do not change assignment, keys, snapshots or storage during a run.

## Run from the host

Use a clean checkout. The suite checks that the Linux ARM64 bundle,
unit and API description match the checkout. The host installs the
[storage verifier](../deploy/systemd/verify-storage) from that checkout
directly on each OS and verifies its digest and successful execution.
The cache must have no nested mounts. Supply a new journal
outside the repository every time.

```sh
run=$(mktemp -d /private/tmp/qualification.XXXXXX)
go run ./acceptance/bundle -target linux/arm64 -o "$run/suite.tar.gz"
mkdir "$run/suite"
tar -xzf "$run/suite.tar.gz" -C "$run/suite"
go test -count=1 -timeout=10m -v -run '^TestUbuntuRescue$' ./acceptance -args \
  -rescue-normal normal -rescue-instance rescue -rescue-cache cache \
  -reboot-bundle "$run/suite" -reboot-evidence "$run/result.jsonl"
```

The host checks the following sequence. Each row requires a new boot.

| Guest | Observation or action |
| --- | --- |
| Normal | Install the shared build and credentials. Enable the normal service without starting it. |
| Rescue | Verify the shared installation. Enable the independent recovery service. |
| Normal | Observe automatic startup, run a helper, stop and drain, withhold its request and verify refusal after restart. |
| Rescue | Reject a stale submission, retrieve normal output and logs and execute a fresh rescue command. |
| Normal | Require continued refusal, restore the exact request, verify the original outcome and run fresh work. |
| Rescue | Confirm the retained rescue outcome and execution counts. |

On success the host removes the test units and their private files,
stops both guests and verifies disk release. Preserve the journal and
use a new output path for each repetition. The default five-minute
recovery allowance covers the entire sequence. Override it with
`-recovery-timeout` and keep the outer Go timeout longer.

Read the last JSON line for the [controller verdict](adr/0022-acceptance-harness.md).
Only `passed` qualifies the run. A verified violation is `failed`.
An environment problem is `infrastructure_error`. An ambiguous action
or unavailable observation can leave the result `inconclusive`.
Require a successful test exit as well, since the journal itself can fail.

## After a failure

Keep the journal and inspect the last recorded action. A failed or
timed-out command may already have taken effect. Do not repeat it,
clear a disk reservation or start the other guest on that assumption.
Check the actual virtual machine and disk ownership independently.
Inspect guest service logs and surviving processes only after confirming
assignment and trust. Preserve the private cache until evidence has
been collected. If state is uncertain, retire the disposable fixture
and provision a fresh pair before another run. Never reuse its test
credentials for a real deployment.
