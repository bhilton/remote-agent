# 0031. What a client says and learns about stops, deadlines and leftovers

- **Status:** accepted
- **Date:** 2026-12-07

## Context
[ADR 0014](0014-stopping-a-process.md) decides how a runner stops a process
and [ADR 0018](0018-leftover-child-processes.md) what happens to leftover
processes. This record decides how that appears in the API
([ADR 0012](0012-http-api.md)): the fields of a start request, the stop
request, and what the process reports.

## Decision
**Start request.**

| Field | Values | Default |
|---|---|---|
| `timeout_seconds` | 1 to 315360000 (ten years) | no deadline |
| `grace_seconds` | 0 to 86400 | 10 |
| `leftover_children` | `stop`, `keep` | `stop` |

- The deadline counts from the start of the command, on a clock that does not
  jump when the system clock is set.
- An explicit `timeout_seconds` of 0 is refused. Leaving the field out is how
  a client asks for no deadline, and a 0 is more likely a mistake.
- One grace period serves the stop request, the deadline and leftover
  processes.
- A request that spells out a default is the same request as one that leaves
  the field out, for a repeat with the same `request_id`
  ([ADR 0027](0027-start-requests.md)).

**Stop request.** `POST /v1/processes/{id}/stop`, with no parameters. The
body is left out or is an empty JSON object.

- The agent records the request and answers at once with the process as it
  is. The client learns of the end by waiting for the process
  ([ADR 0016](0016-waiting-for-completion.md)).
- Status 202 means the stop is asked for. Status 200 means the process had
  already finished and nothing was asked of it.
- The request is safe to repeat. The first one stands.
- A process that is stopped before its command was started never starts it
  and finishes as `stopped`.
- The grace period is the one of the start request. A stop request cannot
  change it.

**Outcomes.** `stopped` for a stop request and `timed_out` for a passed
deadline. `exit_code` is present when the command ended before it had to be
ended by force; after that the code would only say how the runner ended it.
A command that ends by itself while it is being stopped still has the outcome
`stopped` or `timed_out`.

**What the process reports.**
- `timeout_seconds`, when there is a deadline, `grace_seconds` and
  `leftover_children`, as they apply, defaults included.
- `stop`, from the moment a stop is asked for or the deadline passes:
  `reason` (`client` or `timeout`), `requested_at` and `forced`. `forced` is
  true when anything was ended by force.
- `leftover_children_stopped`: how many processes were left behind when the
  command ended and were stopped for that reason.
- `interrupt_reason`: see [ADR 0029](0029-runner-lock-and-control-files.md).

## Alternatives considered
- **`DELETE /v1/processes/{id}` as the stop.** It reads as removing the
  process, which is a different request
  ([ADR 0030](0030-removing-processes.md)).
- **A grace period in the stop request.** A second place to set it raises the
  question of which one applies to the deadline and to leftovers. A client
  that wants a process gone at once starts it with the grace period it wants.
  This can be added later without breaking anything.
- **A stop request that waits for the end.** It would tie up a request for as
  long as the grace period, and the wait request already does that job.
- **A separate grace period for leftover processes.** Nothing has asked for
  it.
- **An absolute deadline, as a time.** It depends on the clock of the SUT
  (ADR 0023).
- **No default grace period**, so that every request must choose. Most
  clients want the same thing, and ten seconds is long enough to flush logs
  and short enough not to hold a test farm.

## Consequences
- A client cannot shorten the grace period of a process that is already
  running.
- The default grace period delays the end of a process with leftover
  programs that ignore the request by ten seconds.
- A client that reads only `outcome` and `exit_code` still gets a truthful
  answer; the other fields add detail.
