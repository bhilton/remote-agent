# Boot and recovery with independent agent state (Q99.4b.2a)

On 2026-12-24 UTC, the two-guest qualification ran on macOS 27.3
ARM64 using Lima 2.3.1 and VZ. The test used the
[Q99.4b.1 images](2026-12-recovery-roots.md#repeat-the-storage-probe)
and an exclusive 1 GiB ext4 disk. Both system disks had their own
mount configuration. The shared disk held the binary, mutual TLS
credentials and independent state. No host directory was shared.

## What ran

The first Ubuntu 26.04 provisioning boot again reached SSH after a
network wait timeout. A subsequent boot of each guest mounted the
expected cache and reached multi-user mode without failed units.
These preparations were outside the qualification deadline.

A development trial and three runs at `2105f7f` passed before the
final changes to how the host classifies missing evidence and server
errors. The table excludes those runs. Each reported run used a
clean checkout of `1887caf`, a matching Linux ARM64 bundle and a new
private host journal. All three ran
consecutively against the same prepared pair with fresh credentials
and run directories.

These runs used `RequiresMountsFor=/srv/cache` and `defaults` in fstab.
The [three guarded runs](2026-12-storage-guard.md#healthy-recovery)
at `bd7faf0` exercised explicit mount dependencies, `nofail` and an
OS-local verifier before agent startup.

| Run | Elapsed | Kernel sessions | Serving instances | HTTP attempts |
| --- | ---: | ---: | ---: | ---: |
| 1 | 75.56 s | 6 | 6 | 16 |
| 2 | 74.51 s | 6 | 6 | 16 |
| 3 | 75.65 s | 6 | 6 | 16 |

Each run made two installation visits and four observation visits.
The host verified disk release before each boot, two distinct stable
root filesystems, one cache UUID and the per-run marker. It checked the
enabled shipped unit, mount dependency, state lock, running binary and
authenticated listener. The normal service restarted after damage
and again after repair on a later boot.

- Normal completed the original helper. With its request withheld, a
  new submission received 503 `request_index_incomplete`.
- Rescue refused the original submission with 409 `agent_instance_changed`.
  The file API returned the original log and captured stdout with the
  expected digests. A new rescue command completed.
- On the next normal boot, the incomplete index still blocked execution.
  Restoring the saved bytes and restarting recovered the original result
  by process ID. A fresh normal command completed.
- On the final rescue boot the original rescue outcome was still readable.
  Execution markers showed one run per accepted helper. Both units were
  removed, both guests stopped and Lima reported the cache unused.

These observations cover PLAT-4, OPS-4, OPS-5, REL-3, REL-4, PROC-2,
SEC-5 and QA-1 for this fixture. The guests are distinct assignments.
The [unguarded baseline](2026-12-storage-failures.md) and
[guarded fault tests](2026-12-storage-guard.md) cover missing or
incorrect storage. Reimaging and physical boot fallback remain open.

For a current guest run, follow the [two-guest qualification](../recovery-qualification.md#run-from-the-host).
Require a pass for `TestUbuntuRescue` and a final host journal verdict
of `passed`. A successful command can also mean the test skipped.

## Hosted test cost

All 400 top-level executions passed in the [hosted measurement](https://github.com/bhilton/remote-agent/actions/runs/51510097846)
at `34e4f42`. That run exercised nine scripted recovery tests and the
expanded guest opt-in check. VM boots require explicit host flags.
The portable suite excludes these host tests.

| Runner | Ordinary | Race | Estimated cost per job |
| --- | ---: | ---: | ---: |
| Ubuntu 24.04 x86-64 | 29.86 ms | 91.34 ms | 121.20 ms |
| Ubuntu 24.04 ARM64 | 32.71 ms | 120.49 ms | 153.20 ms |
| Windows latest | 80.98 ms | 166.12 ms | 247.10 ms |
| Windows Server 2022 | 109.31 ms | 180.84 ms | 290.15 ms |

To repeat the original selection on the [CI matrix](../../.github/workflows/ci.yml),
run these commands from the repository root at `34e4f42`. The same
prefix selects eleven tests at `35af62b`, including `TestRescueCondition`.
Verify five top-level passes per selected test in each build.

```sh
CGO_ENABLED=0 go test -count=5 -json -run '^Test(Rescue|GuestOptIn)' ./acceptance
CGO_ENABLED=1 go test -race -count=5 -json -run '^Test(Rescue|GuestOptIn)' ./acceptance
```

For each repetition, subtract the first top-level run timestamp from
the last top-level pass timestamp. The job estimate adds the two
medians of five repetitions. It includes the existing portion of
`TestGuestOptIn` and excludes compilation and shared suite setup.
Keep current results separate from the [guard timings](2026-12-storage-guard.md#hosted-ci-cost).
Both selections include `TestRescueCondition` and `TestRescueCleanup`.
Runner load varies and jobs overlap, so these figures cannot establish
a change in elapsed workflow time.
