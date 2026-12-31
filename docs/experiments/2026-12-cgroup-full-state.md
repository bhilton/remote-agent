# Linux cgroup recovery with a full state volume

**A readable outcome can precede termination.** After runner loss we
observed `interrupted` with both the command and its child still running
past the command deadline. The agent refused new work until it could
establish cleanup. With the runner alive, the local deadline stopped
both processes even when the client could not record a stop.

These are observations at `b69f683` on 2026-12-31. They exercise
[Q61](../design.md), PROC-2, PROC-3, PROC-5, PROC-6, PROC-11 and
[ADR 0052](../adr/0052-linux-cgroup-recovery.md). They extend the
[process group experiment](2026-12-workload-supervision.md#full-state-during-a-client-stop)
and the [lock and verdict tests](2026-12-ubuntu-full-state.md).
They introduce no new guarantees.

## What failed

We repeated each case three times under each of three conditions.
The tmpfs trials exhausted either data blocks or inodes. The ext4 trials
filled captured stdout and attempted individual page writes after the
first allocation failure. We used a fresh mount for each of 27 trials
because cleanup itself can free capacity.

| Case | At the first check after runner exit | After recovery |
| --- | --- | --- |
| Live runner, client stop, then deadline | All 9 stops returned 500 `disk_full`. All 9 deadlines forced termination of both processes. | All 9 already reported `timed_out`, `cleanup: confirmed` and readiness before we freed the reserve. |
| Kill only the runner | All 9 command trees remained populated. Lookup and identical repeat returned 500 `disk_full` in 8 trials and 200 `interrupted` in one. | All 9 reported `interrupted`, `runner_lost` and `cleanup: confirmed` with both processes gone. |
| Ordinary exit with `keep` | All 9 reported exit zero and `cleanup: unconfirmed` with a live child. Identical repeats returned the exit. DELETE returned 409 `cleanup_unconfirmed`. | All 9 reported `cleanup: released` with the child still alive. We ended each helper separately. |

In all 18 runner-loss and keep trials, agent status returned 200 with
`process_cleanup_ready: false`. A fresh submission returned 503
`cleanup_unconfirmed` and left no execution marker. After recovery all
27 agents reported ready and ran a fresh marker command. No agent restart,
replacement or reboot was needed. A released helper can still use the
device even when the agent admits new work.

## Where space matters

1. **Live runner.** The runner had already written a start event. Later
   journal entries fit, and the agent could rename the existing empty
   `cgroup.pending` marker to `cgroup.confirmed`. By the first check the
   owner file was gone and one previously exhausted block or inode was
   available. A full volume can still prevent recording a final outcome
   when the journal itself needs space.
2. **Lost runner.** Saving `verdict.json` and recording force intent in
   the independent owner are separate writes. With no room for the
   verdict, reads that require settlement can fail. Once the verdict
   fits, lookup can return `interrupted` while the owner is still
   `managed`. The [recovery code](../../internal/cgroup/recovery_linux.go)
   persists force intent before calling `cgroup.kill`. The logs showed
   failed temporary owner writes. The original deadline belonged to
   the dead runner.
3. **Kept child.** The journal established an ordinary exit. Replacing
   the managed owner with a released owner required space. The agent
   preserved the helper and refused history deletion until it could
   complete the handoff.

### Freeing one file after runner loss

After the initial reads we removed one unrelated 4 KiB file, freeing
a block and an inode. We sampled again 4.764 to 4.821 seconds after
opening the fill gate, which followed the running observation. The
command timeout was four seconds.

- In all six tmpfs trials and two ext4 trials, the verdict now existed.
  The response was `interrupted` with `cleanup: unconfirmed`. Both pidfds
  still indicated live processes, `cgroup.events` reported `populated 1`,
  the owner lacked force intent and readiness remained false.
- In the other ext4 trial the writer observed zero available blocks at
  its first failure, but the observer saw one before killing the runner.
  The verdict was already readable at the first check. After removing
  the file, the group had drained by the second check.

We then removed the remaining test reserve. For pending cases the
observer waited for the terminal marker on disk without making further
API calls. The running agent retried cleanup or release on its own.
Earlier reads can themselves trigger verdict settlement. These observations
do not establish a minimum reserve size, a recovery latency bound or
durability across power loss.

## Reproduction

Use a disposable, single-user Ubuntu guest with no unrelated work.
We used Ubuntu 24.04.5 ARM64, kernel `6.8.0-147-generic`, 4 KiB pages
and cgroup v2. The developer agent listens on loopback without
authentication. Run the wrapper as an ordinary user with a systemd user
manager, delegation and noninteractive sudo for mount and unmount.
The ext4 variant also needs loop devices, `mkfs.ext4` and noninteractive
sudo to change ownership of the root of the mounted test image.

The [experiment branch](https://github.com/bhilton/remote-agent/tree/experiment/control-volume)
holds two versions of `probes/volume`. Use a separate checkout for the
probes. Keep these scripts out of the agent installation.

| Source | Mount | Arguments to `sh run.sh` |
| --- | --- | --- |
| [cef6daa](https://github.com/bhilton/remote-agent/tree/cef6daac013e44088e11143d413c32fb3c6d3a64/probes/volume) | 4 MiB tmpfs, 192 inodes | Each of `deadline`, `loss`, `keep` followed by `blocks` or `inodes` |
| [91bbea4](https://github.com/bhilton/remote-agent/tree/91bbea4fa9c5f2b3703994d8db381b9ecbedb5d7/probes/volume) | Fresh 32 MiB ext4 image with 4 KiB blocks and zero reserved percentage | Each case followed by `blocks` |

From each checkout root in the guest, build the static agent with
`CGO_ENABLED=0 go build -o probes/volume/agent ./cmd/remote-agent`.
Alternatively copy the matching cross-build beside the two scripts.
Run each combination three times, for example
`sh probes/volume/run.sh loss blocks`. Keep stdout and stderr outside
the test mount. The wrapper prints its private scratch directory and
unmounts on exit. Verify the transient unit has ended and the volume is
unmounted before removing each scratch directory.

The probe keeps the configuration, binaries, gates and observer outside
state. It checks the actual group membership and owner inode, watches
the runner, command and child through pidfds and uses zero grace. It
holds a 512 KiB filler and sixteen one-page files on the state mount.
The block writer targets captured stdout. The inode case creates empty
files outside the agent's state directory on the same mount. Compare
the reported available blocks and inodes, independent process observations,
owner and markers with the API results. An allocation failure alone
cannot establish how much space remains.
