# 0013. Self-update is pushed by the host, with automatic fallback

- **Status:** accepted
- **Date:** 2026-12-06

## Context
The agent must update itself when a separate host asks (OPS-2). No supervisor
is guaranteed to exist (OPS-1). An agent that fails to come back after an
update leaves the SUT unreachable, and the same binaries may also serve the
SUT's recovery environment.

## Decision
- The host uploads the new version through the agent's API, with a checksum.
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
- **The agent pulls the binary from a URL.** Needs the SUT to reach a download
  server, and adds a second source of trust.
- **A service manager performs the switch and fallback.** Cannot be relied on,
  because the agent may run without one.
- **Replace the binary in place.** Leaves no previous version to fall back to
  and breaks runners still using the old file.

## Consequences
- The old agent is the guard for the new one, so no extra component is needed.
- Runners started by the old version keep running from the old version's
  files. A version is removed only when no runner uses it and it is not the
  fallback.
- Whatever starts the agent after a reboot must find the current version
  (Q34).
- The outcome of the last update is reported through the API and in the
  startup notification.
