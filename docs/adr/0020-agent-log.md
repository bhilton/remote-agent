# 0020. The agent logs JSON lines to files in the state location

- **Status:** accepted
- **Date:** 2026-12-07

## Context
The agent must produce structured logs of its own activity that external log
analytics can consume (OPS-3). It may run with no service manager (OPS-1), so
nothing can be relied on to collect its stderr. The log belongs to state
(ADR 0010). Each file in the state location has exactly one writer. During an
update two agent versions run at the same time for a short while (ADR 0013).
Windows does not reliably rename a file that another reader has open, and
clients read the log through the agent's own file API.

## Decision
- **Format.** One JSON object per line, produced with the standard library's
  `log/slog`. Every line has `time` (RFC 3339, UTC), `level` and `msg`.
  `level` is `DEBUG`, `INFO`, `WARN` or `ERROR`, as `log/slog` writes it.
  Other attributes use the same names as the API where they mean the same
  thing, for example `process_id`.
- **Files.** Written to `state/agent/log/`, named
  `agent-<start time>-<sequence>.log`, so that names sort in time order. The
  start time is the agent's start in UTC, written without separators that a
  Windows file name cannot hold: `agent-20261207T101500Z-000001.log`. The
  sequence has six digits and starts at `000001`. If a name is already taken,
  which can happen when two agents start in the same second, the agent takes
  the next sequence number.
- **Rotation.** A new file is started at every agent start and whenever the
  current file reaches the size limit. A file is never renamed, and never
  written by a second agent. When there are more files than the limit, the
  oldest are deleted.
- **Settings.** `log.level` (`debug`, `info`, `warn` or `error`; default
  `info`), `log.max_file_mb` (default 10) and `log.max_files` (default 10).
- **Durability.** Each line is written as soon as it is produced. It is not
  forced to disk (ADR 0004).
- **stderr.** In developer mode every line also goes to stderr. An error that
  happens before the state location is known, such as a bad configuration
  file, goes to stderr in every mode.
- **Runners** do not write to the agent's log. A runner reports through its
  own record (ADR 0009).
- **Content.** The log does not repeat a process's command text or
  environment. Those are in the process record. Credentials are never logged.

## Alternatives considered
- **stderr only, collected by a service manager.** There may be no service
  manager.
- **One file, rotated by renaming it.** The rename fails on Windows while a
  client is following the file, and two agents would share the file during an
  update.
- **A third-party rotation library.** The logic is small, and the project
  avoids dependencies it can do without (ADR 0011).
- **The operating system's logging service.** Different on each operating
  system, lost at a reimage, and not readable through the agent's file API.

## Consequences
- A client follows the agent's log like any other set of files, with a glob
  pattern (LOG-4).
- The location, the file naming and the three fixed fields are part of the
  documented contract. Individual messages are not.
- Disk use is bounded by `log.max_file_mb` times `log.max_files`, 100 MB by
  default.
- An old file that cannot be deleted because a reader has it open is tried
  again at the next rotation.
