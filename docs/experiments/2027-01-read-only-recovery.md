# Finding a command after the submitting worker dies

2027-01-01 UTC · PROC-2, PROC-5 · [ADR 0027](../adr/0027-start-requests.md)

**The replacement found the right command with zero start requests**
on both hosts, including after agent replacement with the match on page
51. The slowest ordinary search took 0.966 seconds on loopback. Keep
recovery in the framework for now. These measurements do not establish
a remote latency bound or change the API.

## What the framework can do

Keep the original request in the parent before sending it. If the worker
dies before returning a process ID and launch permission has expired,
follow [read-only recovery](../api.md#recover-a-lost-reply). Recheck the
target and environment. Preserve the original instance binding across an
agent restart. Calling the example's `supervise` would submit first.

For this trial we required a complete startup request index and a unique
match across **all** unfiltered pages. This extra check matters even if
the scan finds exactly one command. With the agent offline we
gave the sibling the target's request identity, keeping separate process
IDs. After restart the scan rejected two visible matches. When we made
the sibling request unreadable and restarted, the scan returned the
target as a unique match. In both cases inspection reported
`request_index_complete: false` and the finder withheld the ID.

This conservative rule can also withhold a valid match when unrelated
history is damaged. A complete index describes startup. It cannot rule
out later damage, concurrent changes or a
[submission still in flight](2026-12-workload-supervision.md#a-start-still-in-flight).
The [example](../../examples/workload/supervision.py) compares request ID,
arguments and timeout. The listing cannot verify the full request body.
Keep a miss, ambiguity, incomplete inspection or timeout unresolved.
None authorizes another start.

## Trial

The [workflow] built the agent from `6dda135` and installed the verified
[v0.1.61 wheel][release] in a fresh Python 3.14 environment. We used
loopback mutual TLS, Linux process groups and Windows jobs. The
[controller] launched two identical commands in the same directory with
different request IDs. The submitting [worker] exited after the second
POST returned 201 headers, before decoding the response. The parent
independently observed both PIDs for verification.

- A new worker received the saved request and endpoint. It inspected the
  agent and called `_recover_start` directly. It logged methods before
  sending and rejected writes. We repeated the search after killing only
  the serving agent and starting a new instance over the same state.
- A separate stop used the observer's ID after checking agreement with
  the scan and rereading the request ID, PID and running state. The
  target finished as `stopped`. Its sibling answered a fresh challenge
  and exited normally on release without a stop request.
- With the two finished records restored, a one-second age limit removed
  the target. After confirming `process_not_found`, the finder saw no
  match even with a complete index. The command had run.
- We set a **five-second** illustrative budget before measurement. The
  parent timed worker creation through exit on a monotonic clock. The
  example checks time before each page. Delaying delivery of the final
  page to the decoder by ten seconds demonstrated why the parent must
  also enforce the cutoff. It killed the worker and retained no result.

## Search cost

The [large fixture][seed] added 5,000 finished records with distinct
keys, short commands, journals and empty captures before startup. The
target came last. Each worker made one inspection GET plus one GET per
page of up to 100 records. Bytes count UTF-8 list response bodies before
JSON decoding, excluding inspection, headers and TLS. Times include
inspection, local instrumentation and interpreter startup. Each cell is
one observation on a hosted x86-64 runner.

| Host | Records | Total GETs | List bytes | Original agent (s) | Replacement agent (s) |
| --- | ---: | ---: | ---: | ---: | ---: |
| Ubuntu 24.04 | 2 | 2 | 1,610 | 0.119 | 0.116 |
| Windows Server 2022 | 2 | 2 | 1,554 | 0.204 | 0.202 |
| Ubuntu 24.04 | 5,002 | 52 | 2,347,542 | 0.528 | 0.518 |
| Windows Server 2022 | 5,002 | 52 | 2,347,390 | 0.966 | 0.915 |

All ordinary searches fit the budget, so we did not prototype indexed
lookup. The [tracker](../../internal/tracker/list.go) enumerates IDs on
each page and the client fetches pages serially. An additional 80 ms per
GET would add 4.16 seconds over 52 requests, enough to exceed the budget
in the Windows rows. This is arithmetic, not a network measurement.
Repeat with representative histories and network delays before deciding
on read-only lookup by request ID. Even a faster lookup cannot cancel a
pending submission or establish that a retry is safe.

Use the [completed run][run] artifacts `rows.jsonl` and `revision.txt`.
The [pilot] timed out waiting for a Windows PID marker. The fixture now
launches the base interpreter directly because a virtual environment
launcher can introduce another PID. Both controller workers still use
the installed wheel.

[run]: https://github.com/bhilton/remote-agent/actions/runs/53174618572
[pilot]: https://github.com/bhilton/remote-agent/actions/runs/53174240108
[release]: https://github.com/bhilton/remote-agent/releases/tag/v0.1.61
[workflow]: https://github.com/bhilton/remote-agent/blob/8c19f89b93ab699d34717cbc0b906e69bb327009/.github/workflows/recover.yml
[controller]: https://github.com/bhilton/remote-agent/blob/8c19f89b93ab699d34717cbc0b906e69bb327009/recover.py
[worker]: https://github.com/bhilton/remote-agent/blob/8c19f89b93ab699d34717cbc0b906e69bb327009/worker.py
[seed]: https://github.com/bhilton/remote-agent/blob/8c19f89b93ab699d34717cbc0b906e69bb327009/seed/main.go
