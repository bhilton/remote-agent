# Recovering a Linux command cgroup after runner loss (Q51.4a)

On 2026-12-22 UTC the unmodified agent reported `interrupted` with
`runner_lost` while the command cgroup remained populated.
The command had forked a child in a new session. A controller running as the service account could
terminate that tree without disturbing another command. The same
results held as root and as an ordinary user.

A second build exposed crash windows and injected failures. It showed
why [recovery](../adr/0052-linux-cgroup-recovery.md) needs evidence of
ownership before execution, a recorded exit to authorize retention and
a separate check for surviving work. This tests feasibility for PROC-2,
PROC-5, PROC-6, PROC-11, REL-4, PRIV-1, OPS-2 and OPS-6. The controller
performed recovery. Neither historical build enforced a cleanup gate.

## Repeating the measurement

Use a disposable Ubuntu 24.04.5 ARM64 guest. This run used Lima plain
mode, kernel 6.8.0-147-generic, systemd 255, cgroup v2 and Python 3.12.3.
Build the unmodified control from `./cmd/remote-agent` at
`cd1e2463f4e974562ecc07a7347838311daa8d31` with Go 1.27.5,
`CGO_ENABLED=0 GOOS=linux GOARCH=arm64`.

Reconstruct the temporary controller separately. Run it in a fresh
transient service for each account with
`Delegate=yes`, a 180-second runtime limit and a three-second service
stop timeout. Keep the controller outside the command groups. Launch
the agent as its subprocess with a private state directory, loopback
mutual TLS on port zero, explicit `cgroup` and `max_age_seconds: 0`.
Check the listener PID and start time and the API's selection and
availability on each launch. Stop only the agent when testing restart.
The outer service cleans up all descendants on failure. This arrangement
does not test installation of the shipped unit.

Use a Python command that forks a child immediately. Have the child
start a new session. Mark readiness and receipt of SIGTERM separately
for each process. Have both ignore the signal after marking it and
exit on a release file or after 2,400 sleeps of 25 ms. For retention,
let the parent exit after child readiness. Keep a separate tracked
command running across the tests. Check its populated group and held
runner lock after each forced recovery, then stop it through the API.

For the unmodified control, find the runner from the command's parent
and record the live group's identity externally. For fault injection
only, pin the runner with a pidfd, verify its role and service membership
and send SIGKILL through the descriptor. Read the outcome and the
group's `cgroup.events` separately. Never use the test PID as recovery
authority.

### Temporary instrumentation

For the second build, reconstruct a scratch Go overlay at the same
revision. Leave the agent, tracker, journal format and API unchanged.
Select one fault or pause per
command through its test environment.

1. In [cgroup startup](../../internal/runner/cgroup_linux.go), before
   `cmd.Start`, use the open directory's device and inode, its original
   path and the kernel boot ID. Write them and the test runner PID in a
   private per-case directory outside process history. Create a temporary
   file exclusively, sync, rename and sync its directory. Return any
   error before execution. Precreating the temporary file produced
   `start_failed`, no command marker and no remaining group.
2. For each pause below, publish a marker and wait at most 60 seconds
   for release. Check that the runner holds the lock. Kill it at the
   marker unless the case calls for release. Put the final two pauses
   around the final [journal append](../../internal/runner/runner.go),
   after the tree close attempt. Use `keep` for all six cases.
3. Separately, return EPERM instead of writing to `cgroup.kill`, or
   return EACCES from the runner's population check. Leave the
   controller's view intact. Use zero grace for these client stops.

## Observations

Each pause in the instrumented build gave the same result for both
accounts. The controller observed population independently before cleanup.

| Runner killed at | Outcome | Populated |
| --- | --- | --- |
| Ownership published, before launch | interrupted | No |
| Command started, start event still absent, agent stopped and restarted around runner loss | interrupted | Yes |
| Child acknowledged SIGTERM during a client stop with one second of grace | interrupted | Yes |
| Successful forced kill write, after observing drain | interrupted | No |
| Parent exited, before final append, late stop requested | interrupted | Yes |
| Parent exited, final append complete, runner still holds lock | exited | Yes |

The second case had an empty journal and a live child. In a separate
run, release the pre-append pause after asking for a stop. The response
contained both `exited` and a stop record, and the child lived. Neither
the original `keep` request nor a stop file settles the retention question.

- **Deletion.** After the recorded exit, mark retention outside history,
  delete the process and reuse its request ID. The new process had a
  different ID. Stop it and restart the agent. The original group still
  matched and was populated. Release the child. With an empty nested
  group present, removal returned EBUSY even at `populated 0`. Removing
  the nested directory first succeeded. In another case the API also
  accepted deletion of an interrupted process with live abandoned work.
- **Inherited runner.** Restart the agent in a different subgroup of
  the same delegation with `process_group` selected. Verify the original
  process is running. Kill its runner, observe the unlocked file and
  wait 400 ms without reading the process. A fresh command ran to
  completion before a verdict existed for the earlier command. Looking
  up the earlier process yielded `interrupted`. The controller could
  still reach the original group. This did not test loss of permission.
- **Failed kill.** The runner logged the error and eventually reported
  `stopped` with a populated group. A kill event precedes the write.
  It cannot prove successful termination.
- **Unreadable population.** The runner logged the failure and reported
  `stopped`. Direct removal of an empty leaf succeeded. With a nested
  directory the group remained, but the controller observed it empty.
  Directory presence alone cannot establish surviving work.

### Recovery and path reuse

For abandoned work, have the controller take an exclusive nonblocking
flock on `runner.lock`. Reopen only the expected test leaf under the original private
service, with O_DIRECTORY and O_NOFOLLOW. Compare the boot ID and
the opened directory's device and inode with the saved values. For
populated abandoned groups open `cgroup.kill` relative to that descriptor,
write 1, observe drain, recheck identity and remove the directory.
In a separate case first send SIGTERM through pidfds after checking
each member's group. Both markers appeared during a one-second grace
period. Reacquire the lock and revalidate before escalation. The
concurrent command survived. No command groups remained at teardown.

For a replacement test, kill the runner before command launch, open the empty
directory and its kill file, remove the directory and recreate it at the
same path. Place an unrelated sleep process in the replacement. The
inode changed. Opening the kill file relative to the old directory
returned ENOENT. Writing through the previously opened kill file
returned ENODEV. The replacement stayed populated and the sleep
process survived until separately stopped. Without holding descriptors,
256 create/stat/remove cycles at one path yielded 256 distinct device
and inode pairs per account.

## Limits

This sample cannot prove permanent inode uniqueness, establish identity
across mounts or boots, or make name-based directory removal atomic.
The test used trusted ancestors, one kernel and one architecture.
It did not simulate a machine crash, a hostile workload, an unreadable
ownership store or concurrent replacement during removal. It tested
client stops and omitted a separate deadline fault matrix.

Under [ADR 0052](../adr/0052-linux-cgroup-recovery.md), the runner now
publishes ownership before execution. The agent coordinates automatic
recovery with launch and deletion. Before signaling abandoned work it
takes the original runner lock, verifies the boot, delegation and group
identity and rereads the records. An intact empty journal can precede
the start event. If required evidence is missing or damaged, the agent
withholds signals. It checks for drain independently and retries
unresolved cleanup.

A `keep` request alone grants no release. For surviving children the
agent verifies ordinary exit with `keep` and persists release before
deletion or expiry can discard the evidence. It leaves released children
alone and collects their group once empty
([TestCgroupRetention](../../acceptance/cgroup_linux_test.go)).

Deleting a finished process while its history is still needed returns 409
`cleanup_unconfirmed`. While abandoned work may remain,
`process_cleanup_ready` is false. Admission rechecks and refuses otherwise
valid fresh starts with 503 `cleanup_unconfirmed` without reserving IDs
([TestCgroupRecovery](../../acceptance/cgroup_recovery_linux_test.go)).
Verified empty groups permit new work even while the process still
reports `cleanup: unconfirmed` or directory removal is pending.
Release switching remains [planned for M8](../plan.md#m8-self-update).
