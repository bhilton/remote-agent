# Command ownership when a Linux user service stops

On 2027-01-01 UTC a runner survived stopping its user service while
the user manager stayed alive. Ending the last login session with
lingering disabled produced a different result. The manager exited
and the next agent could no longer verify the original command group.
For jobs that must survive logout, keep the agent in the
[headless system service](../adr/0048-headless-linux-service.md).
Use a [dedicated account](../operations.md#dedicated-account) when appropriate. A system service
under a user account still belongs to the system manager.

This experiment covers Q72 and the session boundary of Q51 (REL-4,
PROC-5, PROC-6, PROC-11). The guest had no graphical session. It does
not establish desktop attachment (PROC-8), hibernation behavior or
support for a shipped user unit.

## Setup

Use a disposable Ubuntu 24.04 guest with cgroup v2 and a separate
observer login. This trial used Ubuntu 24.04.5 ARM64, kernel
`6.8.0-155-generic` and systemd 255. The agent was the published
`v0.1.60` ARM64 binary from
[the tested revision](https://github.com/bhilton/remote-agent/commit/f544fe522d5cf0aabb842c8c430699c050308922).
The [portable bundle](../../acceptance/bundle/README.md) from the same
revision supplied the unit template and `testprog`.

For each trial use private state, disposable mutual TLS credentials and
a loopback listener on port zero. Derive a test unit from the
[system unit](../../deploy/systemd/remote-agent.service) by removing
`User=root` and the install section and substituting absolute paths for
the executable and configuration in `ExecStart`. Keep `Delegate=yes`,
`KillMode=process` and the restart settings. Start it explicitly with
`systemctl --user`. Require a nonroot account and available default
cgroup containment. Read the current port after every start.

Start each command with a fresh request ID bound to the inspected
agent. The [helper](../../acceptance/testprog/main.go) records its
runner PID, writes `before` and a newline, installs a signal recorder
that ignores termination, and spawns a child in a new session. The
child records its PID, installs its own recorder and signals readiness.
Hold both at file gates. Record process IDs, start ticks and cgroup
paths from /proc. Verify that the leader and session child share a
command cgroup separate from the runner and that the child leads its
own session. Keep command deadlines and helper gate timeouts bounded.

## Stop the unit with the user manager still running

Keep the observer logged in as the service account. Use a runtime
unit under `$XDG_RUNTIME_DIR/systemd/user`. Start two trees with
45-second and five-second deadlines, each with one second of grace.
After both are running, read the first seven stdout bytes of the
longer command and stop the service. Require inactive state and the
original agent PID gone. All six runner and command processes retained
their identities and cgroup paths.

Release the longer command's next output gate while the agent is
absent. Wait for the shorter command's runner, leader and child to
disappear while the unit is still inactive. Start the unit again
and verify a changed agent instance on the same boot.

- The shorter command retained `timed_out` with reason `timeout`.
- The longer command was still running. A read from offset seven
  returned exactly `after` and a newline. A stop through the replacement
  returned HTTP 202 and ended the command with `stopped`, reason `client`.
- Both trees recorded graceful signals at the leader and child, forced
  escalation and confirmed cleanup. The original identities matched,
  both command groups disappeared and the replacement reported ready
  for new work.

## End the final login session

Use a separate ordinary account with lingering disabled and a unit
file under `~/.config/systemd/user` so the next login can start it
against the same state. Use a transient system service with
`User=<test account>` and `PAMName=login` to open a single session.
Verify its session count and lingering setting with `loginctl`. Start
one tree with a 120-second deadline, save its identity and output,
then let the login finish without stopping the unit. Observe
`user@<uid>.service` and the account's processes from outside that
session until the manager is inactive. Open a fresh session, check
that the manager PID changed and start the agent again.

In two trials the agent, runner, leader and child were absent once
the manager stopped. The boot ID stayed the same. The new agent
returned the original process and output, `interrupted` with reason
`runner_lost`, and `cleanup=unconfirmed`. It reported
`process_cleanup_ready=false`. In the second trial the recorded
parent inode was 6507. The new service had the same path but inode
7075 and the original command leaf was absent. Under
[ADR 0052](../adr/0052-linux-cgroup-recovery.md), inspecting a
replacement parent cannot prove that the original tree drained.

### Admission and recovery

In the second trial a fresh command that would have written a marker
received HTTP 503 `cleanup_unconfirmed`. Repeating that refused request
65 seconds later on the same instance returned the same error. No marker
appeared. This is the expected refusal when ownership is uncertain.

We shut down and started only this disposable guest. After verifying
the changed boot ID, the next agent reported the original interrupted
outcome and reason, the original seven output bytes, confirmed cleanup
and readiness for new commands. A fresh request with a new ID bound to
the new instance wrote its marker, exited zero and had confirmed cleanup.

The reboot is a recovery control for this trial. Keep the workspace
intact and follow [unconfirmed cleanup](../operations.md#unconfirmed-cleanup)
when the agent cannot verify a tree. Do not remove ownership records
or assume that logging in again restores the original delegation.
