# 0013. Self-update is pushed by the host, with automatic fallback

- **Status:** accepted
- **Date:** 2026-12-06

## Context
The agent must update itself when a separate host asks (OPS-2). No supervisor
is guaranteed to exist (OPS-1). An agent that fails to come back after an
update leaves the SUT unreachable, and the same binaries may also serve the
SUT's recovery environment.

## Decision

This is the design for [M8](../plan.md#m8-self-update). The agent does
not yet implement release switches. Boot-time selection (Q34) and
supervised handover (Q66) remain [open](../design.md#6-open-questions).

- The controller checks the pinned release before preparing the workspace
  for each job of one or more tests (Q97). A pin change authorizes a
  switch in either direction. Reverting the pin requests the previous pin
  even when the current agent is healthy enough to serve requests.
  No separate downgrade flag is required.
- For a controller pin change from A to B, support direct A to B upgrade
  and B to A rollback (Q98). A is the controller's immediately preceding
  pin, even when several published releases lie between A and B. Neither
  direction requires installing intermediate releases. Arbitrary historical
  downgrades are outside the guarantee.
- Keep identification, upload with checksum, switch and outcome reporting
  compatible across supported release pairs. The controller can request
  a switch even if the target lacks the full test API.
- The host uploads the selected version through the agent's API, with a checksum.
- Versions are stored side by side. The previous version is kept.
- The controller can stage a binary during a job. It requests a switch
  between jobs. Upgrades and rollbacks require an idle agent. If tracked
  commands or runners are active or the agent cannot establish that they
  are gone, return busy. Leave the work running and queue nothing. The
  controller reconciles outstanding work and decides when to try again.
  Include unresolved managed cgroup work. Children explicitly released
  on ordinary exit and verified empty groups do not block a switch
  ([ADR 0052](0052-linux-cgroup-recovery.md)).
- When switching, the running agent verifies the checksum and runs the
  selected binary in self-check mode. Serialize the final idle check with
  command admission, including launches in progress and runners still
  exiting. Keep new work blocked across handover until the switch commits
  or fallback restores the serving agent. The self-check and handover
  themselves run outside the tracked command API.
- The running agent stops serving, transfers exclusive state ownership
  and waits for the selected release to report readiness.
- If the new version reports in, the old agent exits and the new version
  becomes current.
- If it does not report in within a time limit, the old agent stops it,
  resumes serving and records the failed update. This is the automatic
  fallback.

## Alternatives considered
- **Switch with active commands.** The controller selects the release at
  the job boundary. Managing live runners across releases would add a
  compatibility obligation without serving that workflow.
- **Queue a switch until idle.** A delayed switch could change the release
  during a later job after the controller had already checked its pin.
- **Rollback to the previous published release.** A controller can skip
  releases. That target could be a build the team has never deployed.
- **Allow upgrades only.** A regression may affect test execution while
  passing startup checks. Automatic fallback would never trigger and a
  reverted pin could not recover the affected targets.
- **The agent pulls the binary from a URL.** Needs the SUT to reach a download
  server, and adds a second source of trust.
- **A service manager performs the switch and fallback.** Cannot be relied on,
  because the agent may run without one.
- **Replace the binary in place.** Leaves no previous version to fall back to
  and breaks runners still using the old file.

## Consequences
- A controller-requested rollback uses the same verification and fallback
  path as an upgrade. If the selected release fails to start, the agent
  that was serving before the switch resumes service. The pin remains
  unmet and the controller withholds tests.
- Verify the actual pin pair before rollout, including rollback after
  the newer release has written state. An older
  release must not lose retained outcomes or execute a retained request
  again. Q67 covers record compatibility and Q98 covers release pairs.
- The old agent guards the new one during the switch. A supervisor
  must still track the correct process across handover (Q66).
- A long-running command can delay a switch. Ordinary restarts still
  preserve running processes (REL-4).
- A version is removed only when no runner uses it and it is not the
  fallback. Release identifiers must name immutable builds. The selected
  `runner_version` (ADR 0009) is independent of the serving agent. Account
  for runners still initializing or exiting. If attribution or liveness is
  uncertain, preserve every release that might be in use. Historical
  records alone do not keep a release in use after its runners exit.
- Whatever starts the agent after a reboot must find the current version
  (Q34).
- Report the last update outcome through the API and include it in the
  [planned startup notification](../plan.md#m9-startup-notification).
