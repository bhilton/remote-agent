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
and the files. Remote log access tails those files in the same way as any
other log file.

## Alternatives considered
- **The agent reads pipes and writes the files.** Lets the agent add per-line
  timestamps and one ordered stream, but puts the agent in the data path:
  slower, and capture stops if the agent stops.

## Consequences
- One tailing mechanism serves process output and arbitrary log files.
- Capture continues while the agent is down, which supports REL-4.
- The agent cannot add per-line timestamps.
- stdout and stderr keep their relative order only when both are sent to the
  same file.
