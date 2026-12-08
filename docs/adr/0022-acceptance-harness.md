# 0022. The acceptance suite is a Go test package that starts its own agents

- **Status:** accepted
- **Date:** 2026-12-07

## Context
ADR 0015 asks for one command that builds the agent, starts it locally and
runs the suite, natively on each operating system. A stock Windows machine has
no `make` and no POSIX shell. Many cases kill and restart the agent, change its
boot identity or switch its security mode, so they cannot share one agent.
Development happens on macOS, while every milestone must pass on Linux and
Windows.

## Decision
**The command** is `go test ./acceptance/...`. Plain `go test ./...` runs the
suite together with the unit tests.

**Starting agents.**
- The suite builds the agent binary once per run, into a temporary directory.
- Each case starts the agents it needs through one helper. The helper writes a
  configuration file ([ADR 0019](0019-configuration.md)) with a temporary
  state location and port 0, so the operating system chooses the port. Cases
  are independent and can run in parallel.
- When an agent is serving, it writes `state/agent/listen.json` with the
  address it is bound to, its process ID and its start time. The file is
  written under a temporary name and renamed, so a reader never sees part of
  it. It is part of the documented contract:

  ```json
  {"address": "127.0.0.1:50123", "pid": 4312, "started_at": "2026-12-07T10:15:00.123Z"}
  ```

  - `address` is an IP address and the real port, also when the
    configuration asked for port 0. An agent that listens on every interface
    writes the unspecified address, `[::]:8443` or `0.0.0.0:8443`; a reader
    on the same machine connects to the loopback address with that port.
  - `started_at` is the value that `GET /v1/agent` reports.
  - The agent does not remove the file when it stops. The next agent that
    serves from the same state location replaces it.
- The helper waits for that file, then for `GET /v1/agent` to answer.

**Checks.**
- The suite checks every response against `api/openapi.yaml`. It may use a
  third-party library to do so. That library is used by the suite only.
- Each case names the requirement IDs it covers.

**Where it runs.**
- On every change, hosted CI runs the suite on Ubuntu 24.04 (x86-64 and
  ARM64) and on Windows, and cross-builds every target.
- On macOS, hosted CI builds and vets the target and does not run the
  suite. Hosted macOS machines are at times unavailable for longer than a
  job may wait for one; the job is then cancelled and the run counts as
  failed, which says nothing about the change and hides the runs that fail
  for a reason. macOS is best effort (PLAT-2) and the agent is developed on
  it, so the suite runs there on a developer's machine.
- Developers run the same command locally.
- Hosted Windows runners provide Windows Server. Windows 10 itself is first
  exercised in stage 2, on virtual machines (M7).

## Alternatives considered
- **A makefile or shell script.** Not available on stock Windows, and it would
  be a second way to run the tests.
- **One agent shared by the whole run.** Faster to start, but restart and
  reboot cases would disturb every other case.
- **The suite picks a free port and passes it to the agent.** Another process
  can take the port before the agent binds it, which makes cases fail at
  random.
- **The agent prints its address on stdout.** Only the process that started
  the agent can read that. An agent started by a launcher or a startup
  mechanism has no such reader.
- **Self-hosted Windows 10 runners from the start.** The exact baseline, but
  hardware to maintain before there is much to test.

## Consequences
- Nothing beyond the Go toolchain is needed to build and test.
- `listen.json` serves anything that starts an agent on port 0. It can be left
  behind when an agent is killed. The process ID and start time let a reader
  tell.
- Behavior that differs between Windows Server and Windows 10 can go unnoticed
  until stage 2. The Windows spikes in the plan should therefore run on
  Windows 10.
- A problem that shows only on a clean macOS machine is found after the
  change is merged, not before. Until then macOS is covered by developers,
  who run the suite there, and by the cross-build, which builds and vets
  every change for macOS. The gate for a milestone stays Linux and Windows
  (PLAT-1, PLAT-2).
- The helper is the only place where the suite controls an agent's lifetime,
  so stage 2 can replace it with one that drives a virtual machine.
