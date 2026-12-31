# Process recovery on a full state volume

## Setup

On 2026-12-17 a disposable Ubuntu 24.04.5 ARM64 guest ran the
[portable suite](../../acceptance/bundle/README.md) under an ordinary
account. The kernel was `6.8.0-147-generic`. Lima VZ ran in plain mode.
Only an empty 4 MiB tmpfs was filled. The test binaries, configuration,
gates and execution markers stayed on the guest's main filesystem.
The host captured the test output and status over SSH.

## Reproduction

At `6b3ba262a00df0bca1bd2ceae9dabf0af1bb8b5e` the last free page
held a request. Its command appended one marker line, but the runner
journal remained empty. A separate probe acquired and released the
runner lock. While space remained exhausted, two lookups, listing and
an identical repeat returned HTTP 200 with state `accepted`. A wait
in the regression case also returned success. After freeing space,
lookup reported `interrupted` with reason `runner_lost`.

The agent could determine that the runner was gone. It could not save
that conclusion. Returning the earlier state concealed a write error
from the caller ([ADR 0012](../adr/0012-http-api.md)). A request that
could not be recorded at all returned 500 `disk_full` and left no mark.

## Measurement

The suite, agent and helper came from `a0b33753c0258a72d501092dddf78ba5785cda21`.
Both `TestFullStateVolume` and `TestFullStateInodes` passed five times
each. The tests use the allocation behavior of this tmpfs to exercise
separate failure points.

- A gated command wrote stdout before the volume filled. Its later
  stderr write needed a new page and left zero bytes. The exit record
  fit in the journal's allocated page. The agent retained exit 6 and
  the stdout prefix across restart. A recorded exit cannot establish
  that capture was complete ([ADR 0005](../adr/0005-processes-write-output-directly-to-files.md)).
- A second request took the last page. Its command ran, but neither
  start nor exit could be recorded. Wait, lookup, listing and an
  identical repeat returned 500 `disk_full`. Changed content returned
  409 `request_id_reused`. A third submission could not record its
  request and left no execution marker.
- After stopping the agent, freeing the filler and restarting on the
  same state, the second process was `interrupted` with reason
  `runner_lost` and no exit code. Both identical repeats returned
  HTTP 200 with the original IDs and each marker held one line.
  A new command exited 0.
- With 48 inodes on the mount, the test left only three available.
  The agent used them for two directories and its request.
  The runner log could not be created. Recording the failed launch
  and then creating the runner lock on a repeat both returned
  500 `disk_full`. Listing also returned 500 `disk_full`. After freeing
  inodes, repeating on the same agent returned the retained process
  with `interrupted` and no exit code. The marker remained absent.
  The failed launch verdict had never reached disk, so the agent could
  no longer prove the command had not run.
- Separately, `TestFullDiskUpload` used a full upload destination with
  writable agent state. The upload returned 500 `disk_full` and left
  no file behind.

The test refused an ordinary guest directory before writing to it.
No test mounts or processes remained. The page test restarted the
agent and the inode test kept it running. A reboot would discard
that filesystem. The experiment does not cover delayed writeback
failures or power loss.

## Filesystem space during exhaustion

On 2026-12-20 the portable suite built from
`bfca350539d2820a5552404548ba3d8badd6ae6c` ran on Ubuntu 24.04.5 ARM64
with the setup above. `TestFullStateVolume`, `TestFilesystemSpace` and
`TestFilesystemSpaceErrors` each passed five times without skips (OPS-8,
[ADR 0050](../adr/0050-target-inspection.md)).

The reported state directory initially had space available. After a
new process request failed with `disk_full`, the same agent reported
4,194,304 total bytes and zero available bytes for that directory.
A link from the ext4 workspace into state gave the same counts.
The workspace itself matched the OS reading on ext4. The ordinary
space query passed in developer mode and over mutual TLS. These runs
did not exercise account quotas.

To repeat only these cases, use the empty mount below and select
`-test.run '^(TestFullStateVolume|TestFilesystemSpace|TestFilesystemSpaceErrors)$'`
on the first suite invocation. Omit the lines from `dd` through the
check for `pad`, keeping the closing parenthesis for cleanup.

## Repeat

Follow the [ARM64 setup](2026-12-ubuntu-arm64-bundle.md#prepare-the-guest)
through bundle extraction. In a fresh Bash session as the same ordinary
user on the disposable guest, paste the printed `suite=...` assignment.
Keep temporary files on the main volume. Only mounting and unmounting
need root. The subshell runs the cleanup trap as soon as the tests
finish or a command fails.

```bash
(
set -eu
test -x "$suite/acceptance.test"
d=$(mktemp -d /var/tmp/state.XXXXXXXX)
sudo -n mount -t tmpfs -o size=4M,nr_inodes=48,nodev,nosuid,noexec,mode=0700,uid=$(id -u) tmpfs "$d"
trap 'sudo -n umount "$d" && rmdir "$d"' EXIT
test "$(findmnt -n -o FSTYPE -M "$d")" = tmpfs
REMOTE_AGENT_STATE_TMPFS="$d" "$suite/acceptance.test" \
    -test.run '^TestFullState(Volume|Inodes)$' -test.v -test.count=5 -test.timeout=3m
test -z "$(ls -A "$d")"
dd if=/dev/zero of="$d/pad" bs=1M count=4 status=none
REMOTE_AGENT_FULL_DISK="$d" "$suite/acceptance.test" \
    -test.run '^TestFullDiskUpload$' -test.v -test.timeout=2m
test "$(ls -A "$d")" = pad
)
```

Check the exit status, the suite revision against the host build and
each named test for a pass without skips. Confirm the mount was removed
before stopping the guest from the host with `limactl stop "$vm"`.
