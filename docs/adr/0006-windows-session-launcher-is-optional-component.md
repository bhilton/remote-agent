# 0006. The Windows session launcher is a separate, optional component

- **Status:** accepted
- **Date:** 2026-12-06

## Context
On Windows, a service runs in an isolated session with no desktop. Processes
that show a GUI must be started in a logged-in user's desktop session
(PROC-7). The agent may also be run without any service (OPS-1).

## Decision
The agent stays a plain process. The optional launcher is planned for
[M7](../plan.md#remaining-machine-and-launcher-work). It will run as a
Windows service under the system account, wait for logon and start the
agent elevated in the user's desktop session.

Only one agent runs per SUT. Running processes under the system account
alongside the desktop agent is not a requirement.

## Alternatives considered
- **Build session handling into the agent.** Makes the agent itself a service
  with two modes and more privileged code.
- **Leave the launcher out of the project.** Every Windows deployment that
  needs a GUI would have to write its own.

## Consequences
- The agent can still be started by anything else: a scheduled task, a login
  script or a developer's shell.
- The launcher service must be registered so that it starts in Windows safe
  mode with networking (PLAT-3).
- The launcher is a natural place to restart the agent after an update or an
  unexpected exit.
