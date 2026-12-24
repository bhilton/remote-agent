# 0048. Headless Linux systemd service

- **Status:** accepted
- **Date:** 2026-12-16

## Context
Tests often need full access to the device (PRIV-1). Tracked commands
inherit the agent's account. The [systemd experiment](../experiments/2026-12-systemd-unit.md)
measured runner survival under a system service running as root.

## Decision
The shipped headless Linux system service runs as root by default (OPS-1).
Document how to override the account for tests that need fewer privileges.
Tests that interact with the desktop require an agent started inside the
logged-in session (PROC-8, Q62).

Use `Restart=on-failure` so an unattended device can recover after an
agent crash. Keep `KillMode=process` as specified in
[ADR 0040](0040-unit-file-keeps-runners-alive.md) so the replacement
agent can pick up running commands (REL-4).

Under [ADR 0051](0051-linux-command-containment.md), enable
`Delegate=yes` for command containment with either account. Check the
effective setting in the shipped-unit test without adding it in the test
override. Keep the runner outside the group it may need to kill.

Use `WantedBy=multi-user.target` so the installer can enable startup
at boot (REL-3). Order the service after `network.target` and set
`RestartSec=5s`. If the configured address is unavailable, the agent
exits on a failed bind and systemd can retry without a tight loop.

Install the shipped unit at `/etc/systemd/system/remote-agent.service`.
Its start command is
`/usr/local/bin/remote-agent serve --config /etc/remote-agent/agent.json`.
The installation example keeps TLS credentials beside the configuration
and sets `state_dir` to `/var/lib/remote-agent`. These paths belong to
the installation example and unit. The agent still requires explicit
configuration outside developer mode.

For installations that survive a reimage, document a systemd drop-in
that replaces `ExecStart` and declares the required mounts. Keep binaries
and configuration on the persistent volume and normally leave state on
the OS volume (OPS-4, OPS-5, [ADR 0010](0010-storage-layout.md)).

For the REL-4 acceptance case in [ADR 0040](0040-unit-file-keeps-runners-alive.md),
install unchanged copies of the shipped unit under unique temporary
names. For root override only `ExecStart` to use the test binary and
a private configuration with loopback mutual TLS and isolated state.
For the ordinary system service also override `User` and `Group` with
the nonzero UID and primary GID of the invoking account. Leave delegation,
kill mode and restart policy to the shipped unit in both cases. Check
the original start command separately and verify effective settings.

Stage the ordinary service under a root-controlled directory. Give it
execute access to the binaries, read access to its configuration and
credentials, and private writable state and workspace. Keep controller
credentials separate. The helper writes timeout evidence beside its
release marker in the workspace. Create that marker exclusively so
the controller cannot follow a link or truncate an existing file.
Confine diagnostic reads to the workspace.

Exercise restart, deliberate stop and start, and automatic replacement
after killing only the main process under each account. Verify a new
service invocation on the same boot, the credentials of agent, runner
and command, and the original running workload with continuous output.
Check survival during the inactive interval. Require the command group
and runner to drain before teardown so emergency cleanup cannot turn a
leak into a passing case.

For each replacement, run a parent with children in its own process
group, a separate group and a separate session. Check their identities,
credentials and placement before and after replacement and during a
deliberate stop. Replay the request, reject a conflict and verify one
execution. Start a second command through the replacement and stop it
gracefully while the original tree stays intact. This exercises admission
with a live inherited runner and isolates the effect of each stop.

Stop the original tree gracefully after restart and stop/start. After
automatic recovery, let the new-session child ignore the graceful
signal and require escalation. This covers both paths without another
service restart. Verify signals, outcomes, confirmed cleanup, continuous
output and fresh admission before the final survivor check. Require
positive results for each child arrangement, replay and both stops.

Use the same opt-in case in both Linux CI jobs and in the Linux portable
suite. Package the unit with the suite so the guest receives the matching
deployment artifact without a checkout ([ADR 0022](0022-acceptance-harness.md)).
Only `REMOTE_AGENT_SYSTEMD=1` requests privileged service testing.

## Alternatives considered
A dedicated unprivileged account would limit access but require extra
provisioning for privileged workloads. Requiring every installer to choose
an account adds a step even for the common full-access deployment.

With `Restart=no`, a crash leaves the controller dependent on another
way to start the agent. With `Restart=always`, even a clean exit can
trigger a competing instance during update handover (Q66).

Waiting for `network-online.target` can delay startup on disconnected
devices even when the agent can listen on all interfaces. Omitting
network ordering would also lose the shutdown ordering that lets the
service stop before the network is taken down.

A template requires substitution even for a local installation and
makes it harder to exercise the shipped file directly. A fixed persistent
mount point would constrain how devices provision their storage.

Using production paths risks disturbing an existing installation.
Generating a test unit could hide a regression in the shipped file.

## Consequences
A trusted controller can execute arbitrary commands as root. Installation
guidance must make this explicit and explain which files the service
account needs to read and write. An account override changes process
credentials. It does not establish membership in a desktop session.

The agent-only kill case must observe systemd starting the replacement
without an explicit start. A deliberate service stop must leave the agent
down until explicitly started. M8 still needs to establish how systemd
tracks a successor during self-update (Q66).

Cleanup must account for surviving runners and commands even on failure.
Remove only the test's processes, unit, drop-in and private files.

## Unattended boot acceptance (M7.15)

Use a separate host case, `TestUbuntuServiceBoot`, with
`-service-boot-instance NAME`, `-reboot-bundle DIR` and
`-reboot-evidence FILE`. Require exclusive assignment of a disposable
Ubuntu 24.04 ARM64 guest. Keep the opt-in mutually exclusive with
rehearsal and every other disruption. Use the pinned management and
mutual TLS connections, off-guest evidence, orderly shutdown proof and
one recovery deadline of [ADR 0047](0047-disruptive-reboot-controller.md).

Install the matching shipped unit under a unique name, with only a
private `ExecStart` override. Protect the executable, configuration and
credentials from modification by other users. Check effective settings,
enablement and ownership of the state lock by the active service main
process (ADR 0049). Complete a tracked helper before reboot. Save its
process and request IDs, exit code, captured output and evidence of one
execution on the host. This isolates startup (REL-3, OPS-1) from the
question of which agent settled unfinished work (REL-2).

Request one orderly reboot. Never retry an ambiguous action. Confirm the
same assignment, persistent marker and a changed kernel session before
contacting the agent again. Leave discovery files in place and never
issue a recovery start. Require a fresh invocation of the enabled unit
on the new boot. Bind the service main PID, lock owner and listener to
the authenticated agent. Verify continuity through the checks.

Allow the service to become ready after SSH within the recovery budget.
Stop before disruption or any submission if evidence recording has failed.
Send each POST only once. After reboot require the retained outcome,
output and single execution by the original ID before submitting
anything. Repeat the same request once and require status 200,
the original ID and still one execution (PROC-2, ADR 0027). Require
a fresh command to succeed. Record the observations before cleanup.
Uncertain identity or missing evidence cannot establish a pass. Never
clean through an untrusted connection or after a possible disruption
without confirming continuity. Disable and remove only this case's
installation and private data. Incomplete cleanup prevents a pass.

## Persistent recovery installation (Q99.4b.2a)

For the [two-guest case](0047-disruptive-reboot-controller.md), use
the shipped unit in both installations. A drop-in declares the cache
mount dependency and selects the shared binary and per-environment
configuration. Both agents use the same disposable credentials and
separate private state directories. Enable the units without starting
them. Observe automatic startup on a subsequent boot before intervening.
Check the effective service settings, live executable, state lock, mount
and authenticated listener. Stop the service and confirm its cgroup
drained before fault injection or trusted repair. This case assumes
healthy storage and leaves the OS images intact.

## Verify persistent storage before execution (Q99.4b.2b)

For normal and rescue services that require persistent state, the
deployment must check the exact mount point, expected filesystem
identity and writable mount before systemd runs the agent on each
start. Keep the check and its expected identity on trusted storage
independent of the volume being checked. Keep the mount dependency
for ordering. If verification fails or is uncertain, leave the agent
down until storage is restored and verified. Never fall back to an
empty history.

The [storage experiment](../experiments/2026-12-storage-failures.md)
shows why ordering alone is insufficient. By the time the controller
can inspect a listener, the service may have opened unintended state.
An agent setting would also be too late to choose which executable
systemd runs, and the configuration itself can be on the wrong volume.
Keep this policy in the deployment so the generic unit can also serve
installations with local storage.

This check addresses provisioning mistakes at startup. A filesystem
UUID can be copied. It cannot authenticate the contents of a writable
cache or replace independent machine assignment. The check cannot
detect a later mount change. Loss of the shared installation can leave
both services unavailable, requiring intervention outside the agent.

### Ubuntu persistent storage profile (Q99.4b.2b.2a)

When the OS can run without the cache, use `nofail` in fstab and
keep the default device timeout. Make the service itself require and
start after the specific mount unit. The OS can then reach other
management services even if the agent's mount job fails.

Run a root-owned OS-local verifier as an `ExecCondition` on every
start. Pass the absolute mount point and the UUID recorded at
provisioning. Require a single unambiguous writable filesystem at
that path. A normal refusal logs the reason and skips execution
without invoking the service's crash restart policy. Restore the
intended storage and explicitly start the service or reboot.

A filtered UUID query can select a hidden filesystem. Inspect the
kernel mount table without that filter and require one exact mount
of the filesystem root with no mounts beneath it. Check both the
mount and filesystem flags. Compare the mount ID with the directory
opened at that path because a mount over its parent can hide even a
unique entry. Keep this Linux-specific check outside the agent.
