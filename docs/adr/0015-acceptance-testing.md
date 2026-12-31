# 0015. Acceptance tests go through the public contract, single host first

- **Status:** accepted
- **Date:** 2026-12-06

## Context
An acceptance suite must cover every promised contract (QA-1). The agent's
hardest behavior involves reboots, hangs and restarts, which are slow and
awkward to test on real machines, especially early in the project.

## Decision
- The suite checks the public API and documented files without importing
  agent internals. The [M9 startup notification](../plan.md#m9-startup-notification)
  will also be observable through the public contract.
- Go alone builds and runs ordinary acceptance cases from source. The
  [harness](0022-acceptance-harness.md) also exercises the installed
  Python wheel with a Python interpreter.
- **Stage 1** runs on a single host. One command builds the agent, starts it
  locally and runs the suite against it, natively on each operating system.
- **Stage 2** adds virtual machines per target operating system for cases that
  need a real reboot, hang, hibernation, safe mode or desktop session.
- Stage 1 reaches reboot handling by restarting the agent with a different
  boot identity, a setting that exists only in developer mode.

## Alternatives considered
- **Virtual machines from the start.** The most realistic, but slow to build
  and slow to run while the design is still moving.
- **Unit tests only.** Fast, but they test the code's structure rather than
  what the agent promises to clients.

## Consequences
- Every requirement in `design.md` should map to at least one suite case.
- Ordinary cases can run on every change without provisioning a guest.
- A simulated reboot tests interpretation of boot identity. Checking
  persistence through power loss requires disrupting the target and
  retaining evidence on a [separate host](0047-disruptive-reboot-controller.md).
- The developer-mode boot identity setting is test-only surface and must be
  impossible to use when security is on.
