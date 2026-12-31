# 0005. Processes write their output straight to files

- **Status:** accepted
- **Date:** 2026-12-06

## Context
Captured stdout and stderr must cost the process under test very little
(PERF-1), must be on disk as evidence (ADR 0004), and must be readable
remotely like any other log file (LOG-1, LOG-2).

## Decision
When output is recorded, the child process's stdout and stderr are opened
directly on files on local disk. The agent does not sit between the process
and the files. Clients follow captured bytes by offset (ADR 0028).

For tracked commands (PROC-3), the agent sets no size limit and records no
truncation flag. Test authors control how much output their commands send
to capture. Deployments provide space for it in the state location (ADR 0010).

Only the writer sees a failed write. A file of the same size could be all
the output of one command or part of the output of another. Free space can
change before the runner checks it, and a command can ignore a write error
and exit successfully. Neither the record nor a normal end to a followed
read (ADR 0028) certifies that capture was complete.

## Alternatives considered
- **The agent reads pipes and writes the files.** Lets the agent add per-line
  timestamps and one ordered stream, but puts the agent in the data path:
  slower, and capture stops if the agent stops.
- **The detached runner drains pipes.** This survives an agent restart.
  The runner could count bytes, discard excess output and detect errors
  writing the files. It would need to keep draining after a limit or error
  to avoid blocking the command. A child kept after the command exits
  (PROC-11) can hold a pipe open beyond the runner's lifetime. Waiting for
  it could delay the outcome indefinitely, and closing the pipe could
  break the child's writes. No requirement justifies that cost.
- **Check file sizes periodically.** A burst can fill the volume between
  checks. Cutting the file back would invalidate offsets clients already
  hold. Even a strict per-process limit could discard the diagnostics at
  the end of a test without reserving space for the outcome.

## Consequences
- One command can fill the state volume. In the
  [full disk experiment](../review-2026-12-after-m3.md#7-measurements),
  stdout filled the volume and a later stderr line was lost. The outcome
  fit in an allocated block. If the journal needs more space, the runner
  may be unable to record even the outcome.
- Clients can resume both captured output and individual file reads by
  offset ([ADR 0032](0032-file-access.md)).
- Capture continues while the agent is down, which supports REL-4.
- The agent cannot add per-line timestamps.
- stdout and stderr keep their relative order only when both are sent to the
  same file.
