# Verify storage before agent execution (Q99.4b.2b.2a)

The [persistent Ubuntu profile](../operations.md#ubuntu-with-persistent-state)
kept the agent down under all four faults on Ubuntu 24.04 normal and
26.04 recovery. Both OS installations remained accessible over SSH.
The [unguarded baseline](2026-12-storage-failures.md) explains why
the service needs both a mount dependency and a storage check.
The manual experiment covered four faults. The [automated case](#automated-storage-faults-q994b2b2b1)
covers three with both disks attached.

## Choosing the check

A native condition using `findmnt --mountpoint /srv/cache --source
UUID=<uuid> -O rw` succeeded on both guests with the correct writable
disk mounted. It also succeeded after mounting the substitute over it.
The filter selected the hidden disk (util-linux 2.39.3 and 2.41.3).
The [helper](../../deploy/systemd/verify-storage) rejected the duplicate
entries in the unfiltered kernel table.

A bind mount over `/srv` hid the expected disk while leaving just one
entry for `/srv/cache`. Checking that row alone accepted the hidden
disk on 24.04. With the visible directory's mount ID checked against
the row, the helper refused this arrangement on each guest.

This is a startup check. It cannot detect a later mount change,
authenticate the contents of a writable cache or establish machine
assignment. [Cloned filesystems](2026-12-recovery-roots.md#switching-roots-on-one-virtual-machine)
can share a UUID.

## Boot observations

On 2026-12-24 UTC the baseline fixture ran on macOS ARM64 with
Lima 2.3.1 and VZ. Each OS used the verifier from `bd7faf0` outside
its cache. The agent was built at `51fc019` with
the same shipped unit. Each guest used `defaults,nofail`, the default
device timeout, explicit `Requires` and `After` dependencies on
`srv-cache.mount` and an OS-local verifier as `ExecCondition`.
All three working installations were in place before service enablement.
Each guest ran one control, four faults and four restorations. The host
submitted no agent work during faults.

| Fault | Normal | Recovery | Observation |
| --- | ---: | ---: | --- |
| Missing fstab entry | 5.09 s | 3.68 s | Required mount unit absent |
| Wrong UUID mounted | 5.10 s | 3.82 s | Condition reported unexpected UUID |
| Read-only cache | 5.61 s | 3.74 s | Condition reported read-only mount |
| Device detached | 91.74 s | 91.88 s | Mount and service dependency failure |

Times are guest `multi-user.target` activation timestamps since
kernel boot, measured once per fault. On 24.04 an independent SSH
probe at 17.02 s saw the mount, service and target jobs still queued
with the disk detached. The same jobs were waiting at 47.51 s on
26.04. These samples establish that SSH was available during the wait.
We did not measure the earliest possible connection.
The default timeout delayed the target but both guests reached it
without emergency mode or a forced stop.

The missing declaration and detached device blocked startup through
mount dependencies. For a wrong or read-only mount, the verifier
refused the volume. A start command can succeed even when the
[condition skips execution](../operations.md#ubuntu-with-persistent-state).

In each fault boot the enabled service had a zero main start timestamp,
PID and restart count. The second check followed six seconds later,
longer than the restart delay. With no declaration the journal had no service
entries. An explicit start in the same boot confirmed the missing
mount unit. For a wrong or read-only volume, the journal recorded
the condition refusal. No new state appeared under the mount point
or on the substitute. Regular state file hashes on the read-only
disk matched the stopped service's files.

The host restored the correct entry or reattached the expected disk
with both guests stopped. All eight restoration boots started the
agent automatically. These runs did not test whether reattaching a
disk to a running guest would start the agent.
Mutual TLS inspection, lookup by the original process ID, byte-exact
output and fresh execution passed. Each guest recorded five distinct
commands with one execution apiece.

## Healthy recovery

Three consecutive [six-boot runs](../recovery-qualification.md) from
a clean checkout of `bd7faf0` passed in 73.59, 75.44 and 74.16 seconds.
Each used a matching ARM64 bundle, fresh credentials, a private run
directory and only the assigned cache attached. Both guests installed
the same verifier digest. The host confirmed successful conditions,
authenticated service identity, refusal during damage, independent
recovery, exact evidence, repair and one execution per accepted helper.
These runs and the manual fault experiment cover PLAT-4, OPS-4,
OPS-5, REL-3, REL-4, PROC-2, SEC-5 and QA-1 on this fixture.
Physical boot and reimaging remain separate qualifications.

## Hosted CI cost

All 100 top-level executions passed in the [measurement run](https://github.com/bhilton/remote-agent/actions/runs/51625227735)
at `4105dc8`. Use the CI runner matrix and run both commands from the
repository root.

```sh
CGO_ENABLED=0 go test -count=5 -json -run '^Test(StorageGuard|RescueCondition|RescueCleanup)$' ./acceptance
CGO_ENABLED=1 go test -race -count=5 -json -run '^Test(StorageGuard|RescueCondition|RescueCleanup)$' ./acceptance
```

| Runner | Ordinary | Race | Estimated cost per job |
| --- | ---: | ---: | ---: |
| Ubuntu 24.04 x86-64 | 35.45 ms | 38.04 ms | 73.49 ms |
| Ubuntu 24.04 ARM64 | 46.94 ms | 51.33 ms | 98.27 ms |
| Windows latest | 3.05 ms | 3.30 ms | 6.35 ms |
| Windows Server 2022 | 2.11 ms | 4.65 ms | 6.76 ms |

Measure from the first top-level run event to the last top-level pass
per repetition. Add the two medians of five repetitions. Windows
exercises the two host harness checks. Ubuntu also runs the shell
verifier tests. The estimate includes the existing cleanup test.
It excludes compilation, shared setup and the temporary measurement
step. Require five passes per applicable test in each build. Windows
builds exclude `TestStorageGuard` entirely. The
[rescue selection](2026-12-rescue-service.md#hosted-test-cost) overlaps
this one, so adding their costs would count shared tests twice.
Parallel jobs and runner load prevent inferring an elapsed CI
change. The portable suite excludes these tests.

## Automated storage faults (Q99.4b.2b.2b.1)

On 2026-12-24 UTC the [two-disk case](../recovery-qualification.md#storage-faults)
ran twice at `9d0d836` on the same disposable ARM64 VZ guests with
Lima 2.3.1. The host recorded 214.88 and 214.33 seconds. Each run
used fresh credentials and a new journal. Both disks stayed attached.
A missing declaration exercises a different systemd failure from an
absent device with a declared mount. Only the manual experiment above
covers the absent device. Detached-cache automation is deferred.
Reimaging and physical fallback remain open under
[Q99](../design.md#6-open-questions).

Each run recorded 16 distinct boots across Ubuntu 24.04 normal and
26.04 recovery. On each OS the missing mount dependency blocked an
explicit start. The verifier refused the populated substitute and the
read-only cache for the expected reasons. All 12 samples showed zero
main process start time, PID and restarts. Neither decoy acquired state.
The read-only state file hashes matched the pre-boot hashes.

All six restorations returned the original command's outcome and output
by process ID with one execution. Eight distinct agent instances accepted
one command each, two controls and six fresh commands. Both guests ended
stopped and both disks free.

For a current run use a separate disposable pair and follow the
[storage fault procedure](../recovery-qualification.md#storage-faults).
Require a pass for `TestUbuntuStorageFailures` and a final host journal
verdict of `passed`. Preserve the journal and disks if the run is incomplete.

Separately, the Python example inspected a real HTTPS agent, returned
exit code 2 with no JSON during an outage and reported the replacement
instance at the same address. This verifies what a controller can
observe. The host needs separate access to diagnose the storage fault.

### Hosted cost of the new cases

The [timing run](https://github.com/bhilton/remote-agent/actions/runs/51634284335)
at `705f032` measured the six scripted storage tests and
`TestController/inspect`. Windows skips the shell comparison of mount
tables. No hosted job boots a guest.

| Runner | Ordinary | Race | Python inspection |
| --- | ---: | ---: | ---: |
| Ubuntu 24.04 x86-64 | 65.71 ms | 69.54 ms | 409 ms |
| Ubuntu 24.04 ARM64 | 75.67 ms | 79.70 ms | 448 ms |
| Windows latest | 14.36 ms | 19.72 ms | 2618 ms |
| Windows Server 2022 | 26.54 ms | 37.08 ms | 2763 ms |

For a current check, run from the repository root with the
[Python development prerequisites](../../python/README.md#development).
The scripted storage cases and the [installed-wheel inspection](../../acceptance/controller_test.go)
run without booting guests or changing mounts.

```sh
storage='^TestStorage(Assignments|Fixture|TableDrift|OptIn|Refusal|MissingStart)$'
CGO_ENABLED=0 go test -count=5 -json -run "$storage" ./acceptance
CGO_ENABLED=1 go test -race -count=5 -json -run "$storage" ./acceptance
CGO_ENABLED=0 PYTHON_CLIENT_INTEGRATION=1 go test -count=3 -json \
  -run '^TestPythonClient$/^controller$/^inspect$' ./acceptance
```

Keep skip events. `TestStorageTableDrift` skips on Windows or without
`sha256sum`. Require five passes per applicable storage test in each
build and use the event spans above. Require three passes for
`TestPythonClient/controller/inspect`. Take the median of that subtest's
durations to include healthy inspection, outage and return while
excluding wheel setup. These case durations do not measure the change
in total workflow time.
