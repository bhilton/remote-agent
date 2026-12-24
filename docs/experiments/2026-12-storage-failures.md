# Persistent storage failures at service startup (Q99.4b.2b.1)

A populated directory on the OS disk and a substitute filesystem both
produced a running agent with a complete request index. A read-only
cache allowed execution and repeated failures opening the lock. The
[deployment decision](../adr/0048-headless-linux-service.md#verify-persistent-storage-before-execution-q994b2b)
requires verification before execution. This experiment measures the
baseline. Q99.4b.2b.2 will qualify the safeguard.

## Fixture

On 2026-12-24 UTC, the host ran the [pinned Ubuntu images](2026-12-recovery-roots.md#repeat-the-storage-probe)
on macOS ARM64 with Lima 2.3.1 and VZ. Normal (24.04) and recovery
(26.04) used separate roots. Only one guest ran at a time.
Both had 2 CPUs, 2 GiB RAM, a 10 GiB system disk and no host shares.
The guests shared an exclusive 1 GiB ext4 cache and a separate 768 MiB
ext4 substitute with a different UUID. The two roles had distinct
directories on each disk.

Use the [preparation procedure](../recovery-qualification.md#prepare-once)
with a second blank raw disk, formatting disabled in Lima. Independently
identify both new disks before creating the two filesystems once.
Keep the expected identities off the cache. Check the guest SSH key,
root and attachment on each visit. Require both guests stopped and both
disks unused before changing attachments or handing off to the other OS.

Build `./cmd/remote-agent` at `7e65a11` for `linux/arm64` with
`CGO_ENABLED=0`. Install the [shipped unit](../../deploy/systemd/remote-agent.service)
on each OS and enable it for the next boot. Use the following drop-in,
substituting `recovery` for `normal` on 26.04.

```ini
[Unit]
RequiresMountsFor=/srv/cache
[Service]
ExecStart=
ExecStart=/srv/cache/normal/remote-agent serve --config /srv/cache/normal/agent.json
```

Before mounting, populate that directory on the OS disk. Do the same
on each filesystem separately. Give each copy the same executable,
private disposable server credentials, client CA, role-specific
`boot_mode`, loopback listener and relative `state_dir` of `state`.
Start with no state on the substitutes and put a distinct backing
marker beside each copy. A missing binary or invalid credentials
would mask unintended startup. Keep the client key outside those
directories. Use pinned SSH to invoke a root-only client that sends
mutual TLS requests over guest loopback.

## Procedure

1. Boot with an fstab entry for the expected UUID at `/srv/cache`
   using `ext4 defaults 0 2`. Inspect the agent. Bind a fresh request
   to its instance, append a unique value to an OS-local witness and
   print the value. Save the process ID, exit status and output.
2. Stop the service, confirm the main process is gone and the service
   cgroup empty or absent. Change only the indicated fstab entry or
   virtual disk assignment. Sync and stop the guest before modifying
   any attachments.
3. Record host intent and observations outside the guest. Check the
   kernel boot ID, mount source, UUID, options, marker, effective
   service dependencies, main process and current boot journal.
   For a live agent, match the executable path and digest, lock holder
   and listening PID to the service. Read `GET /v1/agent` and inspect
   the new state files. Send no commands during a fault.
4. Record the fault result before restoration. Return to the expected
   disk and default entry on a separate boot after **each** fault.
   Verify automatic startup and readiness. Retrieve the original result
   and stdout by process ID, check one execution in the witness, then
   run a fresh command and verify its result and execution count.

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

**Detached device.** Keep the default entry and both guests stopped.
Remove only the expected cache from the guest's Lima `additionalDisks`
list for one boot. Keep formatting disabled. Bound `limactl start`
with `--timeout=125s`. Save the host result before any restoration.

To retain evidence without SSH, enable an independent observation
service on the OS disk before detaching. Use `DefaultDependencies=no`,
`After=systemd-remount-fs.service systemd-journald.socket`,
`IgnoreOnIsolate=yes` and `WantedBy=sysinit.target`. Write the kernel
boot ID, device inventory, fstab and queued jobs to a boot-specific
file under `/root`. Sync, wait 106 seconds, then record the inventory,
mount, service state, targets and current-boot journal and sync again.
Keep the observer independent of the agent and its mount.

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
