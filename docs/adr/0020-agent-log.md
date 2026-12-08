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
clients read the log through the agent's own file API. The clock of a system
under test cannot be trusted ([ADR 0023](0023-boot-identity-and-boot-mode.md)):
it can be set back between two agent starts or while an agent runs.

## Decision
- **Format.** One JSON object per line, produced with the standard library's
  `log/slog`. Every line has `time` (RFC 3339, UTC), `level` and `msg`.
  `level` is `DEBUG`, `INFO`, `WARN` or `ERROR`, as `log/slog` writes it.
  Other attributes use the same names as the API where they mean the same
  thing, for example `process_id`.
- **Files.** Written to `state/agent/log/`, named
  `agent-<start time>-<sequence>.log`. The start time is the agent's start
  in UTC, written without separators that a Windows file name cannot hold:
  `agent-20261207T101500Z-000001.log`.
- **Sequence.** The sequence number is one more than the highest in the
  directory, whichever agent start wrote that file. It is `000001` only in a
  directory with no log files, and it has at least six digits. If a name is
  already taken, which can happen when two agents start in the same second,
  the agent takes the next number.
- **Order.** The order of the files is the order of their sequence numbers.
  It does not come from the clock. Names sort in the same order as text for
  as long as the clock was never set back and the sequence has six digits.
  Two agents that run at the same time can give two files the same number;
  those are ordered by name.
- **Rotation.** A new file is started at every agent start and whenever the
  current file reaches the size limit. A file is never renamed, and never
  written by a second agent. When there are more files than the limit, the
  oldest are deleted: the ones with the lowest sequence numbers, and never
  the file being written. A file in the directory that is not named like a
  log file is neither counted nor deleted.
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
- **Deleting the oldest files by the start time in the name, or by
  modification time.** Both come from the clock. After the clock is set
  back, a running agent's own files have the earliest names: it deleted
  what it had just written and kept older files for good, and at every
  later start the log of the run before was deleted while a file named
  under the later clock stayed.
- **A sequence that begins at `000001` at every start.** It orders the
  files of one start only, so the order across starts would again have to
  come from the clock.
- **A record of the order in a file of its own.** Every file in the state
  location has one writer, and two agents share the directory during an
  update. The names already hold the order.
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
- A reader that wants the files in the order they were written sorts them
  by sequence number, not by name.
- The agent reads the names in the log directory at every start and every
  rotation.
- The sequence starts again at `000001` when the log directory is emptied.
