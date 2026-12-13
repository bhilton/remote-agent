# 0043. Wait and return captured output on start and lookup

- **Status:** accepted
- **Date:** 2026-12-12

## Context
A controller often needs the exit code and diagnostics of a short preparation
command in one request (PROC-12). It must still be able to recover the outcome
after a lost response (PROC-2, ADR 0027).

## Decision
`POST /v1/processes` and `GET /v1/processes/{id}` accept the same independent
query options. Validate them before starting anything. They change only the
answer. They never enter the recorded request or its fingerprint.

- `wait=finished` uses the ordinary wait (ADR 0028), including on a repeat.
  The optional `timeout` is 0 to 3600 whole seconds, default 60. The wait
  starts after acceptance or lookup. Its expiry returns the current state,
  which can still be `accepted` or `running`. Neither expiry nor disconnect
  stops the command.
- `include_output=true` adds `data` and `more` to each stream captured in
  its own file, after any wait. Read the first 65,536 bytes at most per
  stream. For each stream use one size for the snapshot, the read bound
  and the comparison. Encode the bytes as base64, including an empty
  string for zero bytes. A file that has yet to appear counts as empty.
  A read failure fails the request under ADR 0012. The process stays
  tracked. If the process directory was removed before the read, the
  process is unknown (404, ADR 0030). Without the output option both
  fields are absent.

The Go client takes `ProcessOptions` on `StartProcess` and `Process`.
`Wait` selects the wait, a zero `WaitTimeout` leaves the default to the
server, and `IncludeOutput` selects decoded bytes. The zero options
request neither.

## Alternatives considered
- A separate execution path would duplicate tracking, deadlines and recovery.
  A Go helper alone would leave other controllers paying for several requests.
- Limiting the option to start would cost separate output reads after a
  timeout. Both operations already return the same process.
- A selectable limit would add another parameter to validate. A fixed
  prefix bounds the JSON cost and the byte endpoints already serve any size.
- Per-stream errors would require every client to handle partial success.
  A client can retry with the same `request_id` without requesting output.

## Consequences
A successful start returns 201 and a repeat 200. Removal remains separate
so a lost answer can be recovered while the record exists. A true `more`
means the snapshot held additional bytes. Resume at the decoded length
(ADR 0028). False promises neither complete capture nor an end to future
writes, including by a surviving child. Capture remains unlimited and best
effort (ADR 0005).
