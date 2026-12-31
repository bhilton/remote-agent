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
- A request that arrives after the command has ended by itself, while its
  leftover processes are being stopped, is recorded and starts nothing. The
  original grace period continues from command exit. The late request
  cannot restart or shorten it.

**Outcomes.** `stopped` for a stop request and `timed_out` for a passed
deadline. Keep the command's own `exit_code` even if
children require force. Omit a status indistinguishable from the runner's
forced termination ([ADR 0014](0014-stopping-a-process.md)).
A command that ends by itself while it is being stopped still has the outcome
`stopped` or `timed_out`.

A command that had ended by itself before a stop reached it has the outcome
`exited` and its exit code. That holds for a stop request that arrives while
leftover processes are being stopped, and for one that crosses with the end
of the command. The deadline is for the command: one that passes after the
command has ended is no stop.

**What the process reports.**
- `timeout_seconds`, when there is a deadline, `grace_seconds` and
  `leftover_children`, as they apply, defaults included.
- `stop`, from the moment a stop is asked for or the deadline passes, and
  from then on for as long as the process is known: `reason` (`client` or
  `timeout`), `requested_at` and `forced`. When `stop` is present, `forced`
  reports whether the available history records the runner's decision
  to escalate. It can be true while the command still runs or alongside
  its own exit code. Escalation during leftover cleanup alone creates
  no `stop`, but can appear with a late stop and `outcome: exited`.
- `leftover_children_stopped` gives the best-effort count the runner uses
  to decide whether to clean up after ordinary exit. It is zero without
  an `exited` outcome or when `leftover_children` is `keep`. Membership
  can change during enumeration. A populated group can count as one if
  enumeration fails, and a failed Windows job query can yield zero.
- `interrupt_reason`: see [ADR 0029](0029-runner-lock-and-control-files.md).

### Published contract errata

These clarifications apply from v0.1.0. Both fields describe evidence
available to the runner. Neither certifies a termination or a drained
tree. The wire fields, stored events and client decoding stay unchanged
under [ADR 0012](0012-http-api.md). See the [Linux process-tree observations](../experiments/2026-12-linux-process-tree.md).

The runner writes `killed` before requesting force. A failed write can
leave `forced` false despite escalation. A visible event can survive a
runner crash before the OS call. Linux [recovery](0052-linux-cgroup-recovery.md)
uses recorded escalation to avoid repeating grace and verifies drain
independently. Its own actions do not set `stop.forced`.

## Alternatives considered
- **Record escalation only after a successful force request.** A crash
  between the request and the write could cause recovery to repeat
  grace. Success also cannot distinguish an empty tree from a process
  killed by the request.
- **Add a second escalation flag.** It would duplicate the same evidence.
  Recording the OS result separately would add a write without resolving
  which processes exited voluntarily.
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
- **A stop request that ends leftover processes at once.** The process would
  finish sooner. A stop would then be graceful while the command runs and
  forced once it has ended, and a client cannot tell which of the two it is
  asking for: the process is `running` in both. A client that wants
  everything gone at once starts the process with the grace period it wants.
- **The outcome `stopped` for every stop that was answered with status
  202.** One rule for a client to learn. A command that ran to its end would
  then be reported as stopped, and a controller that takes `stopped` for an
  aborted test would misjudge a test that completed.
- **Reporting `stop` only when a runner carried the stop out.** The answer
  to a stop request shows the stop before any runner has seen it, so the
  field would be there and then be gone from the finished process.
- **An absolute deadline, as a time.** It depends on the clock of the SUT
  (ADR 0023).
- **No default grace period**, so that every request must choose. Most
  clients want the same thing, and ten seconds is long enough to flush logs
  and short enough not to hold a test farm.

## Consequences
- A client cannot shorten the grace period of a process that is already
  running.
- With default grace, the runner gives leftovers ten seconds to exit
  before forcing the tree. Waiting for the tree to drain can delay
  completion further (ADR 0014).
- A client that reads only `outcome` and `exit_code` still gets a truthful
  answer; the other fields add detail.
- A finished process can report `stop` with an outcome other than `stopped`
  or `timed_out`: `exited` when the command had ended by itself, and
  `interrupted` when the runner was gone before it could act. A client
  decides by `outcome` and reads `stop` to learn that its request was
  received.
- A stop request and the end of a process can cross. The request is then
  answered with status 202 and the finished process, whose `stop` can carry
  a `requested_at` later than its `finished_at`.
- A stop request does not shorten the wait for a process whose leftover
  processes ignore the request to end.
- The agent reports a stop from the request it recorded, also for a finished
  process. The runner does not look for a request once the command has
  ended.
