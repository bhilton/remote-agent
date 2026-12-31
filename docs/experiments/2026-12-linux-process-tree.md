# Linux children outside the command's process group

On 2026-12-22 UTC at `f359eea3e8a1f605e78593596da37e976005034c`,
a child that changed its process group continued writing after the agent
reported the command finished. It did not need to start a new session.
This exposed a gap in the whole-tree guarantees then described for
stop, deadline and default cleanup in [PROC-5, PROC-6 and PROC-11](../design.md)
and the [API](../../api/openapi.yaml).

The escape still applies to `process_group`, the Linux `--dev` default
and an explicit option in normal mode. Normal mode defaults to a private
cgroup v2 subtree per command, with no automatic fallback
([ADR 0051](../adr/0051-linux-command-containment.md)).
[TestCgroupLifecycle](../../acceptance/cgroup_lifecycle_linux_test.go)
checks stop, deadline and cleanup across group and session changes.
Q51 still tracks desktop and recovery launches.

## What survived

The same 18 cases ran in each of three contexts on one Ubuntu 24.04.5
ARM64 Lima guest. The probe ran directly in an SSH session, in a transient
systemd user service and in a transient system service. Both services had
`Delegate=yes`. All three ran the agent as an ordinary user and gave the
same results. Each cell describes the child after the API returned
`state: finished`.

| Trigger | API result | Inherited group | New group, same session | New session |
| --- | --- | --- | --- | --- |
| Client stop, default or keep | `stopped`, forced | Gone | Alive | Alive |
| Deadline, default or keep | `timed_out`, forced | Gone | Alive | Alive |
| Parent exit, default | `exited`, code 7 | Gone, 1 stopped | Alive, 0 stopped | Alive, 0 stopped |
| Parent exit, keep | `exited`, code 7 | Alive | Alive | Alive |

Of 45 cases requiring cleanup, 30 left a live child. All nine intentional
retention controls behaved as requested. A child outside the group never
recorded SIGTERM. Every surviving child wrote another 14 or 15 bytes in
the 600 ms after the final response. No child classified as gone wrote
another byte. The parent had ended in all 54 cases.

The [process group implementation](../../internal/runner/tree_unix.go)
targets the original group for both SIGTERM and SIGKILL. On normal exit, the
[Linux count](../../internal/runner/tree_linux.go) excludes processes in
other groups. With zero members, [cleanup](../../internal/runner/supervise.go)
ends immediately. The [stop](../../acceptance/process_stop_test.go)
and [leftover](../../acceptance/process_leftover_test.go) cases spawn
children that inherit their group. Those cases could not detect this escape.

`stop.forced` records escalation. Every stop and deadline journal contained
`stopping`, `killed` and `finished`, including those with a survivor.
`leftover_children_stopped` reports the best-effort count of tracked
processes before cleanup after ordinary exit
([ADR 0031](../adr/0031-stop-deadline-and-leftover-contract.md)).
Neither field establishes that the machine is clear for the next job.

## Repeating the measurement

Use a disposable guest. This run used kernel 6.8.0-147-generic, systemd
255, cgroup v2 and Python 3.12.3. Build `./cmd/remote-agent` with Go
1.27.5, `CGO_ENABLED=0 GOOS=linux GOARCH=arm64` from an archive of the
revision above. Use a private state directory and developer mode on
`127.0.0.1:0`. Reconstruct the temporary controller below using that
revision's HTTP API on loopback.

1. Start a Python command via `argv`. Fork one child. In the child,
   either leave the group alone, call `os.setpgid(0, 0)`, or call
   `os.setsid()`. In each process install a SIGTERM handler that writes
   its own marker and returns. Have the child append one byte to a
   private file every 40 ms. Give both processes a 40 s alarm.
2. Set `grace_seconds` to 1. For each group variant, cross three triggers
   with two policies, omitting `leftover_children` or setting it to
   `keep`. For deadline cases alone set `timeout_seconds` to 3 at start.
3. Wait for both handlers and the first byte. Open pidfds for both
   processes and validate PID, group, session and start ticks against
   `/proc/<pid>/stat`. Verify both stayed in the controller's cgroup and
   the API still reports running. Discard a case that misses readiness.
4. POST to the process's `/stop` endpoint and require 202, let the
   deadline expire, or release the parent to exit with code 7. Poll
   the process by ID until finished. Compare pidfd exit indications with
   the byte count change over 600 ms. Recheck the survivor's identity.
5. In cleanup release survivors via a separate marker, force termination
   through the saved pidfds if needed and verify exit. Check journals and
   verify no probe processes remain before removing private state.

## Can an ordinary account isolate a command?

A separate probe tried to create a private child cgroup below its own.
Where permitted, a helper moved itself there via `cgroup.procs` before
forking a child that called `setsid()`. The observer verified exactly
those two members before writing `1` to that leaf's `cgroup.kill`.
A sibling stayed outside the leaf. The observer used pidfds to check
both exits, stopped the sibling and removed the empty leaf.

| Launch as the same ordinary user | Observation |
| --- | --- |
| SSH session | Creating the leaf failed with permission denied |
| Transient system service, `User=<uid>`, `Delegate=no` | Same refusal |
| Transient system service, `User=<uid>`, `Delegate=yes` | Both exited, sibling alive |
| Transient user service, default settings or `Delegate=yes` | Both exited, sibling alive |

Use `systemd-run --collect --wait --pipe --same-dir` for the temporary
services, with `--user` for the user manager. The system manager required
administrative access to launch the service under the selected account.
The user service result describes permissions on this guest only.

Delegation alone left the agent results unchanged. A private cgroup
provided a way to force termination in the separate probe. Killing the
whole service cgroup would also target the agent, runners and unrelated
commands. The [follow-up prototype](2026-12-linux-command-cgroups.md)
tested placement before fork, graceful stop, intentional retention and running
commands across service restart ([ADR 0040](../adr/0040-unit-file-keeps-runners-alive.md)).
The probe did not exercise the shipped root unit, desktop or recovery
sessions, migration out of a cgroup, or a machine without cgroup v2.
