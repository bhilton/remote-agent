# 0050. Report the execution context at startup and disk space on demand

- **Status:** accepted
- **Date:** 2026-12-18

## Context

Controllers routinely check the OS release and available disk space before
staging a test (OPS-8, Q96). A service can run under a different account
and working directory than an interactive command. The test workspace,
agent state and temporary files can occupy different volumes. A command
to diagnose a full state volume can itself fail because every command
needs a process record (PROC-2).

## Decision

Extend `GET /v1/agent` with the following startup observations. Keep
`version` for the agent and `os` for the operating system family.

| Field | Meaning |
| --- | --- |
| `os_distribution` | Linux distribution identifier, for example `ubuntu`. |
| `os_version` | Distribution release on Linux, numeric major, minor and build on Windows, product version on macOS. Preserve the release as a string. |
| `user` | Effective account name, qualified on Windows where available. Obtain it from the operating system. |
| `elevated` | Boolean. On Windows report whether the agent process token is elevated. On Unix report whether the effective user ID is zero. |
| `cwd` | Absolute working directory inherited by commands that omit `cwd`. |
| `state_dir` | Absolute configured state directory holding process records and captured output. |
| `temp_dir` | Absolute default temporary directory seen by the agent at startup. A command can override its own environment. |

Omit unavailable observations without blocking startup. Preserve a known
`false` for `elevated`. An absent field means unknown. Elevation is a
diagnostic and does not establish access to a particular resource.
Describe the running environment even when booted into recovery.
Detailed hardware and software inventory stays in the framework.

`GET /v1/files/space?path=...` takes an existing absolute directory under
the path rules of [ADR 0032](0032-file-access.md). On each call return
the integer byte counts the OS reports to the agent account for the
filesystem serving that directory. Follow symbolic links. `total_bytes`
is the reported capacity and `available_bytes` is the space available to
the caller. Both may reflect quotas, as on Windows with
[GetDiskFreeSpaceEx](https://learn.microsoft.com/en-us/windows/win32/api/fileapi/nf-fileapi-getdiskfreespaceexw).
Zero available bytes is a successful observation. Use the existing file errors
for a missing, inaccessible or wrong-type path. Never substitute another directory or zero on error.

## Alternatives considered

- **Run a tracked command for each check.** This requires platform-specific
  tools and writable agent state for routine observations.
- **Require capacity independent of quotas.** The physical volume size
  can overstate what the account can use and may be unavailable on shares.
- **Report a single disk figure at startup.** It can be stale before the
  first test and describe a different volume than the destination.
- **Return full inventory and environment variables.** The framework
  already gathers application-specific details. Returning the inherited
  environment could disclose credentials.

## Consequences

A controller can check the workspace and state volumes independently.
It still sets its own thresholds and handles `disk_full` because a query
does not reserve space. A reported path does not guarantee existence or
writability. Controllers must keep test inputs and cleanup outside agent
state.
