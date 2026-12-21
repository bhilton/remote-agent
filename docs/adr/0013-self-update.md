# 0013. Self-update is pushed by the host, with automatic fallback

- **Status:** accepted
- **Date:** 2026-12-06

## Context
The agent must update itself when a separate host asks (OPS-2). No supervisor
is guaranteed to exist (OPS-1). An agent that fails to come back after an
update leaves the SUT unreachable, and the same binaries may also serve the
SUT's recovery environment.

## Decision
- The controller pins the exact agent release for a test (Q97). A pin
  change authorizes a switch in either direction. Reverting the pin
  requests the previous pin even when the current agent is healthy
  enough to serve requests. No separate downgrade flag is required.
- For a controller pin change from A to B, support direct A to B upgrade
  and B to A rollback (Q98). A is the controller's immediately preceding
  pin, even when several published releases lie between A and B. Neither
  direction requires installing intermediate releases. Arbitrary historical
  downgrades are outside the guarantee.
- Keep identification, upload with checksum, switch and outcome reporting
  compatible across supported release pairs. The controller verifies the
  running release before preparing a workspace. It does not need the
  target to support the full test API to request a switch.
- The host uploads the selected version through the agent's API, with a checksum.
- Versions are stored side by side. The previous version is kept.
- When the host requests the switch, the running agent:
  1. verifies the checksum,
  2. runs the new binary in a self-check mode,
  3. starts the new version and stops serving,
  4. waits for the new version to report that it is serving.
- If the new version reports in, the old agent exits and the new version
  becomes current.
- If it does not report in within a time limit, the old agent stops it,
  resumes serving and records the failed update. This is the automatic
  fallback.
- The host may ask for the switch to happen immediately or when no processes
  are running.

## Alternatives considered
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
- The old agent is the guard for the new one, so no extra component is needed.
- Runners started by the old version keep running from the old version's
  files. A version is removed only when no runner uses it and it is not the
  fallback. Release identifiers must name immutable builds. The selected
  `runner_version` (ADR 0009) is independent of the serving agent. Account
  for runners still initializing or exiting. If attribution or liveness is
  uncertain, preserve every release that might be in use. Historical
  records alone do not keep a release in use after its runners exit.
- Whatever starts the agent after a reboot must find the current version
  (Q34).
- The outcome of the last update is reported through the API and in the
  startup notification.
