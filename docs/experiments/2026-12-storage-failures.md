# Persistent storage failures at service startup (Q99.4b.2b.1)

**Unguarded baseline on disposable guests.** The configuration below
deliberately omitted the storage verifier. For deployment, follow the
[persistent Ubuntu profile](../operations.md#ubuntu-with-persistent-state).
Use a separate disposable pair for the [current fault tests](../recovery-qualification.md#storage-faults).

A populated directory on the OS disk and a substitute filesystem both
produced a running agent with a complete request index. On a read-only
cache the executable started but the agent repeatedly failed to open
its lock. No commands were submitted during faults. These observations
explain the [deployment decision](../adr/0048-headless-linux-service.md#verify-persistent-storage-before-execution-q994b2b)
to verify storage before execution. See the [guarded results](2026-12-storage-guard.md)
for Q99.4b.2b.2.

## Fixture

On 2026-12-24 UTC, the host ran the [pinned Ubuntu images](2026-12-recovery-roots.md#repeat-the-storage-probe)
on macOS ARM64 with Lima 2.3.1 and VZ. Normal (24.04) and recovery
(26.04) used separate roots. Only one guest ran at a time.
Both had 2 CPUs, 2 GiB RAM, a 10 GiB system disk and no host shares.
The guests shared an exclusive 1 GiB ext4 cache and a separate 768 MiB
ext4 substitute with a different UUID. The two roles had distinct
directories on each disk.

Lima formatting was disabled. Each blank raw disk was identified
independently and formatted once. The host kept expected identities
off the cache and checked the SSH key, root and attachment on each
visit. Changes to attachments and handoffs required both guests
stopped and both disks unused.

The fixture used `./cmd/remote-agent` built at `7e65a11` for `linux/arm64`
with `CGO_ENABLED=0`. Each OS enabled the [shipped unit](../../deploy/systemd/remote-agent.service)
with this experimental drop-in, using `recovery` in place of `normal`
on 26.04. The baseline used `defaults` without the `nofail` option in
the [current setup](../recovery-qualification.md#prepare-once).

```ini
[Unit]
RequiresMountsFor=/srv/cache
[Service]
ExecStart=
ExecStart=/srv/cache/normal/remote-agent serve --config /srv/cache/normal/agent.json
```

The underlying OS directory and each filesystem held separate working
copies of the same executable, private disposable server credentials,
client CA and configuration. Each role had its own `boot_mode`, a
loopback listener and a relative `state_dir` of `state`. The substitutes
started without state. A distinct marker identified each backing store.
A missing binary or invalid credentials would mask unintended startup.
The client key stayed outside those directories. The host used pinned
SSH to invoke a root-only client over guest loopback with mutual TLS.

## Procedure

1. Each guest booted with the expected UUID at `/srv/cache` using
   `ext4 defaults 0 2`. The host inspected the agent and bound a fresh
   request to its instance. The command appended a unique value to an
   OS-local witness and printed it. The host saved the process ID,
   exit status and output.
2. After stopping the service, the host confirmed the main process was
   gone and the service cgroup empty or absent. Only the selected fstab
   entry or virtual disk assignment changed. The guest synced and
   stopped before any attachment change.
3. The host retained intent and observations outside the guest.
   Checks covered kernel boot ID, mount source, UUID, options, marker,
   effective service dependencies, main process and current boot journal.
   For a live agent the host matched the executable path and digest,
   lock holder and listening PID to the service, read `GET /v1/agent`
   and inspected the new state files.
4. The host recorded the fault result before restoration. A separate
   boot after **each** fault restored the expected disk and default entry.
   The host verified automatic startup and readiness, retrieved the
   original result and stdout by process ID and checked the witness for
   one execution. It then verified a fresh command and its execution count.

The order in each guest was missing declaration, substitute volume,
read-only cache and absent device. Each fault was exercised once per
OS. The boot times below are individual observations from the guest
monotonic clock, measured from kernel startup. They exclude host
startup and provisioning.

## Observations

| Boot configuration | Ubuntu 24.04 normal | Ubuntu 26.04 recovery |
| --- | --- | --- |
| Expected disk, initial control | Started at 4.70 s | Started at 3.33 s |
| Omit the cache entry | Started at 4.38 s | Started at 3.23 s |
| Point the entry at the substitute UUID | Started at 5.32 s | Started at 3.22 s |
| Expected UUID with `ro` | Lock errors at 4.59, 9.86, 15.13 s | Lock errors at 3.62, 8.90, 14.17 s |
| Expected UUID, disk detached | Dependency failure at 91.78 s | Dependency failure at 91.96 s |

Start times use `ExecMainStartTimestampMonotonic`. Errors and failed
jobs use current-boot journal timestamps.

**Missing declaration.** The agent ran from the ordinary directory on
the root filesystem. Its effective dependencies omitted `srv-cache.mount`.

**Wrong volume.** Both `Requires` and `After` included `srv-cache.mount`.
The mount succeeded and the agent ran from the substitute. In both
writable fault cases the service created state, acquired its lock and
answered over mutual TLS. It reported the configured boot mode, a
fresh instance, a complete request index, available containment and
cleanup readiness. No request tested command admission on that storage.

**Read-only volume.** The agent exited while opening `agent.lock`.
The shipped restart policy launched it again. In each guest, the
sorted paths and SHA-256 hashes of regular state files matched across
two samples, after stopping the healthy service and during the fault.
The read-only mount prevented state writes but allowed the binary to run.

**Detached device.** With both guests stopped, the host removed only
the expected cache from the guest's Lima `additionalDisks` list for one
boot. The default entry remained in place and formatting stayed disabled.
The host ran `limactl start` with `--timeout=125s` and saved the result
before restoration.

An independent observation service on the OS disk retained evidence
without SSH. It was enabled before detachment with `DefaultDependencies=no`,
`After=systemd-remount-fs.service systemd-journald.socket`,
`IgnoreOnIsolate=yes` and `WantedBy=sysinit.target`. It wrote the kernel
boot ID, device inventory, fstab and queued jobs to a boot-specific
file under `/root`. It synced, waited 106 seconds, then recorded the
inventory, mount, service state, targets and current-boot journal and
synced again. It depended on neither the agent nor its mount.

Neither guest returned SSH in 125 seconds. The live host verdict
was inconclusive in both cases. Lima still showed the guest running
with only the substitute attached as an additional disk.
The ordinary stop on 26.04 stalled.
For restoration the host used a forced stop on each disposable guest,
confirmed both guests stopped and both disks free, then reinstated
the original disk list and booted the affected guest.

After restoration, the OS-local records showed the missing device,
the waiting service job, a timeout for the expected UUID and dependency
failures for both `srv-cache.mount` and `remote-agent.service`.
The main start timestamp and restart count were zero. Both guests
entered emergency mode. This evidence explains the failure after the
fact. An unreachable guest alone cannot establish refusal.

## Recovery and limits

All eight restoration boots started the service automatically. The
original process ID, successful exit and output survived every fault.
Each OS-local witness contained five distinct entries, one for the
initial command and one after each restoration.

The first 26.04 provisioning boot encountered the [network wait](2026-12-recovery-roots.md#first-boot-of-ubuntu-2604).
An initial client preflight rejected a temporary certificate missing
an authority key identifier. The fixture reissued the certificates
and verified the chains before the measured boots.

These observations cover startup and recovery for PLAT-4, OPS-4,
OPS-5, REL-3, REL-4, PROC-2, SEC-5 and QA-1 on this fixture. They do
not establish behavior with cloned identities, a compromised cache,
runtime disk loss, reimaging or firmware fallback. A missing shared
installation can require recovery outside the agent.
