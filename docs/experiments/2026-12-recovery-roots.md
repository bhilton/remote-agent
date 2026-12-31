# Booting independent Ubuntu roots with a persistent cache (Q99.4b.1)

Two disposable Lima guests completed two round trips from Ubuntu 24.04
to Ubuntu 26.04 and back. Both could read and write the same ext4 cache.
The normal guest had no block device for the rescue root. This handoff
provided the storage fixture for the [service runs](2026-12-rescue-service.md)
(PLAT-4, OPS-4, [ADR 0053](../adr/0053-serving-instance-identity.md)).

## What changed across boots

On 2026-12-24 UTC the host ran macOS 27.3 on ARM64 with Lima 2.3.1 and
VZ. The checkout was `f7ba066`. No agent ran in this experiment.
Each guest had two CPUs, 2 GiB of RAM, a 10 GiB system disk and access
to one 1 GiB raw Lima disk. Plain mode disabled host directory sharing.
The host stopped the active guest and checked that Lima released the
disk before starting the next guest. No guest ran concurrently.

| Observation | Normal | Rescue |
| --- | --- | --- |
| Ubuntu ARM64 | 24.04 | 26.04 |
| Kernel | 6.8.0-147-generic | 7.0.0-44-generic |
| PID 1 | systemd 255 | systemd 259 |
| Root filesystem UUID prefix | `da3ec87b` | `10f4a0b7` |
| Kernel boot ID prefixes in order | `4bb5677b`, `60577b06`, `e8123555` | `78922d9b`, `59fd2b34` |

The host recorded full IDs and random markers. The table abbreviates
them for readability. Each root kept its private marker. Neither guest
could see the other root's marker or filesystem UUID. Both saw the
same cache UUID (prefix `c8a5f12d`) at `/srv/cache`. Rescue read the
normal marker and wrote its own in a separate directory. Normal read
both after returning. On subsequent boots the mount was already active
when the host connected. This does not establish service ordering.

## First boot of Ubuntu 26.04

VZ reported running at 03:45:48 UTC. SSH connected at 03:47:55.
The guest journal showed DHCP on `enp0s1` before cloud-init could
rename the busy interface to `eth0`. The generated network wait expected
`eth0`. It started at 3.51 seconds of guest uptime and timed out at
123.63 seconds. The interface then became `eth0`. The guest reached
`multi-user.target` with a failed `systemd-networkd-wait-online` unit.
This agrees with [Lima issue 4792](https://github.com/lima-vm/lima/issues/4792).

On the next rescue boot Lima reported ready in six seconds and the
wait unit succeeded. No network settings were changed between boots.
Provision and check the images before measuring a recovery deadline.
Record failed units even when SSH succeeds. A first-boot failure is a
separate finding from the result of a subsequent transition.

## Switching roots on one virtual machine

A second probe kept the normal Lima instance, its VZ identifier, EFI
variable store, network adapter and cache. With the instance stopped,
the host set aside its boot disk and substituted a fresh copy of the
26.04 system disk prepared by Lima. The serial console reached a 26.04
login prompt. Lima refused the different SSH host key. Startup timed
out while the guest remained running. This transition failed.

The host stopped the guest. Lima still listed the cache as in use.
After confirming VZ shutdown, stopped instances and no open handles on
either disk, the operator cleared the stale reservation. Do not automate
an unlock on timeout. A timeout cannot establish that the guest stopped.

The host read the rescue SSH public key from the stopped VM's root
filesystem and verified it matched the reported fingerprint. Subsequent
starts selected the corresponding saved pin before boot with strict SSH
checking enabled. The normal root and pin were restored together.
The fresh rescue boot wrote another cache marker. Normal read it on
return. A complete repeat with both pins prepared passed.

| Prepared transition | Kernel boot ID prefix | Cache observation |
| --- | --- | --- |
| Normal | `4c7cc600` | Read rescue marker |
| Rescue | `d5679726` | Automatic mount, all three cache markers present |
| Normal | `dcf9518c` | Automatic mount, rescue marker retained |

The host compared the VZ identifier and MAC address across these starts.
Both stayed fixed. The two copies of the 26.04 image also shared a root
filesystem UUID. Use UUIDs to check mount selection alongside independent
assignment and per-run markers. A cloned filesystem can carry the same ID.

## Recommendation and limits

The [Q99.4b.2 qualification](../recovery-qualification.md) uses two
prepared guests with an exclusive cache handoff. This avoids moving
Lima's internal disk files and gives each guest its own SSH pin.
Record both assignments explicitly. The [storage guard](2026-12-storage-guard.md)
checks mount selection at startup. A matching UUID cannot establish
machine assignment or authenticate cache contents.
Keep the host's evidence and bounded observations
separate from restoration ([ADR 0047](../adr/0047-disruptive-reboot-controller.md)).

Neither layout exposed the normal disk for imaging from rescue.
Importing a scratch raw disk with `limactl disk import` produced a
different file. A write to an imported copy alone cannot prove a change
to the next boot disk. Both cloud images also use the same root, boot
and EFI labels. Before attaching both disks, establish unambiguous boot
and mount selection. For Q99.4b.3 require the actual modified target to
boot with the expected replacement image. Use a dedicated boot fixture
or a disposable physical target if Lima cannot provide that handoff.
Leave firmware fallback and deployment qualification to Q99.4b.4.

The probe did not test agent behavior, credential survival, service
readiness, reimaging or a firmware-selected boot. The cache used its
own virtual disk. Production storage permissions and isolation still
need independent verification.

## Repeat the storage probe

Use an empty private `LIMA_HOME` and disposable disks. Use the following
server images from the installed Lima templates. Keep the digests pinned
so a later image cannot change the test unnoticed.

| Image | SHA-256 |
| --- | --- |
| [Noble 20261017](https://cloud-images.ubuntu.com/releases/noble/release-20261017/ubuntu-24.04-server-cloudimg-arm64.img) | `50e24e1fb79e89116e939d90aa7738f7af48c442fa1bc2510131e0b39c50348e` |
| [Resolute 20261129](https://cloud-images.ubuntu.com/releases/resolute/release-20261129/ubuntu-26.04-server-cloudimg-arm64.img) | `acb311a9343b123eab094ffd2bc21ba29dea96a39d40f24f0aff3feef1492a89` |

1. Create the shared disk with `limactl disk create cache --size 1GiB --format raw`.
   Use one YAML file per guest with the corresponding ARM64 image and
   digest, `vmType: vz`, `plain: true`, `mounts: []`,
   `ssh.loadDotSSHPubKeys: false` and
   `additionalDisks: [{name: cache, format: false}]`.
2. Start normal. Check the root with `findmnt /` and inspect the devices
   with `lsblk -f`. Format only the new blank cache disk as ext4 once.
   Never derive the device to format from an example device name.
3. On first use in each guest, add the cache by filesystem UUID to
   `/etc/fstab`, reload systemd and mount at `/srv/cache`. Check the
   exact mount with `findmnt -M /srv/cache -o SOURCE,UUID,FSTYPE,OPTIONS`.
   Write distinct random markers under `/root` and the guest's cache
   directory. Keep copies on the host and sync before shutdown.
4. Alternate normal, rescue, normal, rescue, normal. Require a stopped
   guest and unused disk in `limactl list` and `limactl disk list`
   at every handoff. Stop if ownership is uncertain. Check
   `/etc/os-release`, `/proc/sys/kernel/random/boot_id`, the root,
   cache, markers and `systemctl --failed` on each boot. Check automatic
   mounting before any manual action on return visits.
