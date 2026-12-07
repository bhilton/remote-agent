# 0015. Acceptance tests go through the public contract, single host first

- **Status:** accepted
- **Date:** 2026-12-06

## Context
An acceptance suite must cover every promised contract (QA-1). The agent's
hardest behavior involves reboots, hangs and restarts, which are slow and
awkward to test on real machines, especially early in the project.

## Decision
- The suite is black-box. It uses only the API, the startup notification and
  the documented files on disk. It never reaches into the agent's code.
- The suite is written in Go, so the project needs one toolchain.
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
- The suite runs in seconds to minutes on a laptop, so it can run on every
  change.
- A simulated reboot does not prove that data reaches the disk before a real
  power loss. Only stage 2 covers that.
- The developer-mode boot identity setting is test-only surface and must be
  impossible to use when security is on.
