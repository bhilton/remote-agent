# Rehearse a tracked workload on Ubuntu ARM64

On 2026-12-16 the external controller exercised the preparation phase
of [ADR 0047](../adr/0047-disruptive-reboot-controller.md) with a real
agent in the [Ubuntu guest](2026-12-ubuntu-arm64-bundle.md). The case
checks QA-1, PLAT-1, SEC-8 and target assignment (Q79). The guest stayed
up. See the [forced](2026-12-ubuntu-rel2.md) and
[orderly](2026-12-ubuntu-graceful.md) reboot measurements for REL-2.

## Observations

The host and extracted bundle were built from
`230893eaefa97f7881a0e2ebc6a12238e59ef55c`. The guest ran Ubuntu
24.04.5 ARM64 with systemd 255 under Lima 2.3.1 in VZ plain mode.
A second run at `805257ff38ad1d850d4aee470ff114379ae73881` confirmed
the combined unit identity check. Both runs made four authenticated
HTTP requests each.

1. The agent reported Linux ARM64 with developer mode disabled. Its
   start time matched the listen file. The active unit's main PID
   matched the file's PID.
2. One submission returned a newly created process in `accepted`.
3. Looking up that ID returned `running`. A separate SSH connection
   verified the helper's unique loopback response and the original
   unit invocation and PID. The host released the gate over SSH.
4. A wait without output returned the same process and request IDs,
   `finished`, `exited` and the deliberate exit code 6. A nonzero
   expected code distinguishes the helper's final step from a default
   zero value.

The host recorded successful service shutdown, credential removal and
guest directory cleanup. The [independent forced restart](2026-12-ubuntu-reboot.md)
tested guest continuity separately. Neither run establishes that a
tracked workload is reported as interrupted across a real reboot.

## Repeat

### Prepare the host

Use a clean checkout on the Mac and an exclusively assigned running
Ubuntu 24.04 ARM64 guest prepared as in the
[M7.5 guest setup](2026-12-ubuntu-arm64-bundle.md#prepare-the-guest).
Stop after inspecting the guest, before transferring the suite. Confirm the
SSH host key and leave automatic forwarding and mounts disabled.
The guest needs a unified cgroup hierarchy, Bash, tar, SHA-256 tools
and permission for noninteractive `sudo systemd-run` and `sudo systemctl`.
Only temporary unit management needs elevated privileges for rehearsal.
The guest needs no checkout, Go toolchain or installed agent service.

The [current controller](../../acceptance/rehearsal_test.go) requires
`Delegate=yes` on transient agent units and checks readiness for
cgroup containment before binding new work to the inspected instance.
The historical runs predate delegation. Lima plain mode applies to
the VM. The controller authenticates the agent with mutual TLS.

Run on the host from the repository root. Use absolute paths outside
the checkout because Go runs the test from the acceptance package directory.
The host stages a small archive in memory and limits each bundle input
to 32 MiB. It sends the two binaries, configuration and agent-side
credentials. The controller key and signing keys stay on the Mac.

```sh
set -e
out=$(mktemp -d)
echo "$out"
mkdir "$out/bundle"
go run ./acceptance/bundle -target linux/arm64 -o "$out/bundle.tar.gz"
tar -xzf "$out/bundle.tar.gz" -C "$out/bundle"
test "$(cat "$out/bundle/revision.txt")" = "$(git rev-parse HEAD)"
```

Stop here if preparing another case. Return to its instructions in the
same host shell. Select exactly one case with its own instance flag and
a fresh journal. A successful Go command alone can hide a skipped test.
Check the named pass and match the journal revision to the build.

### Run the rehearsal

Replace `disposable-ubuntu` with the assigned instance. This case
releases the gate without rebooting the guest.

```sh
go test -count=1 -v -timeout=5m -run '^TestRebootRehearsal$' ./acceptance \
    -args -rehearsal-instance disposable-ubuntu \
    -rehearsal-bundle "$out/bundle" -rehearsal-evidence "$out/run.jsonl"
```

Use `-count=1` because the guest's state is external to Go's test cache.
Verify that the named test ran, its final record has `rehearsal_passed`
set to true and cleanup succeeded. Keep the journal private. It includes
local paths and assignment identifiers. Never retry a lost submission.
Inspect cleanup evidence before another run. On failure the guest may
retain state and logs for diagnosis. If assignment is uncertain, verify
it independently before any further guest action.
