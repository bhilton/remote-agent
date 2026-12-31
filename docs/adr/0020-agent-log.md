# 0020. The agent logs JSON lines to files in the state location

- **Status:** accepted
- **Date:** 2026-12-07

## Context
The agent must produce structured logs of its own activity that external log
analytics can consume (OPS-3). It may run with no service manager (OPS-1), so
nothing can be relied on to collect its stderr. The log belongs to state
(ADR 0010). The serving agent takes the [exclusive state lock](0049-state-ownership.md)
before opening the log. A future handover must preserve this single
writer rule (Q66).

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
  `agent-<sequence>.log`, for example `agent-000001.log`.
- **Sequence.** At startup, continue after the highest number in the
  directory or start at `000001` if there are no log files. Use at least
  six digits. During rotation, also account for the current sequence
  even if someone removed its file. Create each
  file exclusively. If the name is taken, try the next number so an
  existing file is never overwritten.
- **Rotation.** Start a file at every agent start and before a line would
  take a nonempty file over 10 MiB. Keep a longer line whole. Never rename
  a file or share it between writers. Keep ten files, including the current
  one. Delete the lowest sequence numbers first, skipping the current file.
  Ignore files outside the naming pattern.
- **Settings.** `log.level` selects the minimum level (`debug`, `info`,
  `warn` or `error`) and defaults to `info`.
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
- **One file, rotated by renaming it.** A Windows reader that opens
  the file without delete sharing can prevent rotation.
- **Time in file names or ordering by modification time.** The clock can
  move backwards. Each line already records its time, and only the numeric
  sequence gives a reliable order across starts.
- **Configurable rotation limits.** OPS-3 needs structured logs. Fixed
  limits keep disk use predictable without extra settings to validate.
- **A sequence that begins at `000001` at every start.** It orders the
  files of one start only, so the order across starts would again have to
  come from the clock.
- **A record of the order in a file of its own.** The names already hold
  the order across restarts. Another file would have to stay in sync
  with creation and pruning.
- **A third-party rotation library.** Numeric sequence allocation and
  pruning need little code to enforce the ordering and sharing rules
  ([dependency policy](0024-dependencies-and-cgo.md)).
- **The operating system's logging service.** Different on each operating
  system, lost at a reimage, and not readable through the agent's file API.

## Consequences
- A client follows the agent's log like any other set of files, with a glob
  pattern (LOG-4).
- The location, the file naming and the three fixed fields are part of the
  documented contract. Individual messages are not.
- The usual disk budget is 100 MiB. A long line or a failed rotation can
  take a file over its limit.
- An old file that cannot be deleted because a reader has it open is tried
  again at the next rotation.
- A reader that wants the files in the order they were written sorts them
  by sequence number, not by name.
- The agent reads the names in the log directory at every start and every
  rotation.
- Emptying the directory resets the sequence on the next start.
