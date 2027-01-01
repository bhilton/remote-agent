# Requests from a test framework integrating Remote Agent

**Discussion only.** We would like to know which failure cases a framework
can handle with the existing agent and installed Python client. Start with
the first comparison below. A working example or a documented limitation
can answer a request without an API change. These requests do not change
the [requirements](design.md), accepted decisions or [plan](plan.md).

## The integration we need to evaluate

A Python controller runs tests on a remote machine in two ways:

- It launches a script or several commands directly, sometimes keeping a
  server or monitor running beside the test.
- It launches one standalone executor for a phase of a test. The executor
  runs a program that starts tools locally, sometimes concurrently. It can
  run the same program without an agent. The controller reads progress and
  results from files and can stop the entire phase.

The controller owns the overall time budget and decides whether another
test can use the machine. The executor owns individual tool timeouts and
knows which failures the program can recover from. The agent manages the
outer command. It should not need to interpret test events, results or
power transitions. A slow reader should not hold up ordinary tool launches.

Use synthetic tools and the examples in this repository. No external
framework, private packages, hardware-specific tools or scheduler are
needed for the first comparison.

## 1. Can the outer supervisor finish cleanup after executor death?

Related: PROC-2, PROC-5, PROC-6, PROC-11, QA-1.

Use the existing trials as baselines. The [Linux experiments](experiments/2026-12-workload-supervision.md#linux-nested-operations)
compared executor and runner death and showed a new-session child escaping
process-group cleanup. The [cleanup rechecks](experiments/2026-12-workload-supervision.md#framework-cleanup-reconciliation)
showed that confirmation can arrive after the first finished snapshot.
The [controller-loss trial](experiments/2026-12-workload-framework.md#results)
relied on an agent deadline.

What remains is a matched script and executor comparison: can both keep a
helper alive until phase end and clean up without observer intervention?
For each containment mode, compare what the installed client can establish
with what an independent observer sees. Isolate controller loss from timer
expiry. Reuse earlier results where they already answer a case.

1. Run the same helper tree under a shell script and a standalone executor.
   Let a short-lived tool leave a helper that must remain usable until
   phase end. On Linux have a descendant create a new session. Start an
   unrelated command through the agent as a control.
2. In separate trials let the phase finish, stop it through the client,
   kill the executor before it writes its final result, restart only the
   HTTP agent, and kill only the agent's per-command runner. Distinguish
   these from losing the Python controller while the executor is healthy.
3. Record what the public client sees immediately and after bounded
   rechecks of the same process. Independently pin process handles before
   each fault and check exits **before** fixture teardown. Challenge the
   unrelated command after each fault. Do not let the observer perform
   cleanup until it has recorded survivors.

Use the default outer leftover policy. A helper surviving an inner tool
is not permission to keep it after the phase. Use a separate fixture if
needed rather than weakening the [reference executor](workload-reference.md)
requirement that each operation drain. Compare delegated Linux containment
with an explicit process-group control. On Windows include nested jobs and
distinguish failure before assignment from loss after assignment.

Report the test outcome, process cleanup and decision to reuse separately.
An accepted stop is not proof of exit. A pending cleanup observation is
not proof of a leak. An empty process tree is not proof of device health.
If new launches are blocked, show which diagnostics and recovery operations
are still available. Include a controller-loss control without an agent
deadline, with an independent teardown limit on a disposable target. This
distinguishes cleanup caused by a timer from cleanup caused by owner loss.

## 2. Can a replacement worker find a launch without submitting it?

Related: PROC-2, [ADR 0027](adr/0027-start-requests.md).

Two workers can run identical commands in the same directory. Comparing
process inventories by command text can miss a command present in both
snapshots or select the other worker's launch. The parent can retain a
request ID before submission, but the worker may die before returning a
process ID. By then permission to launch may have expired.

The [installed-client trial](workload-events.md#qualification-against-a-real-agent)
already covers an initial miss, late execution and recovery across pages.
The [split-body trial](experiments/2026-12-workload-supervision.md#a-start-still-in-flight)
shows why even positive readiness cannot rule out a late start.

Have a replacement worker recover one of two identical launches after a
lost reply. Follow the [read-only recovery procedure](api.md#recover-a-lost-reply):
use the unfiltered page scan in [`_recover_start`](../examples/workload/supervision.py),
not `supervise`, which submits before attempting recovery. Assert **zero
start requests from the replacement worker**. Keep the original instance
binding. Repeat across agent replacement, with the match on the last page
and with expired history. Leave an inconclusive search unresolved. In a
separately authorized stop, verify that only the identified command stops.

Measure requests, bytes and elapsed time for a complete paginated search
with small and large retained histories. Set the controller's remaining
recovery budget before the trial. If scanning cannot finish within it,
evaluate **read-only lookup by request ID** against that baseline. Show
how uncertainty is reported when the index is incomplete or identity is
ambiguous. A faster lookup would not cancel a pending submission or prove
that retrying is safe.

## 3. Can the controller keep control while evidence is delayed?

Related: PROC-3, PROC-5, PROC-9, LOG-1 through LOG-4, FILE-1.

Combine the [live event example](workload-events.md) with the
[concurrent tools](../examples/workload/reference/plugin.py). Use the
installed Python client over mutual TLS. Keep test-specific checks in the
fixture so a second program can run without changing the controller.

Use a separate program for the recoverable timeout below. Keep the
[reference workload](workload-reference.md) unchanged: reaching A's requested
duration allows continuation, but an unexpected timeout fails that sample
and skips C even after verified cleanup.

| Exercise | What we want to observe |
| --- | --- |
| Let the separate program handle A's timeout while B and its child run | Start C only after confirming A and its descendants are gone and both B and its child answer a fresh challenge without receiving a stray stop. If cleanup is uncertain, do not start C. |
| Stall a callback and one of two readers of the same log while another stream is busy | Completion detection, deadline enforcement and stop remain usable. Show how the parent bounds a worker that cannot return. |
| Disconnect mid-record, rotate a file, exceed follower capacity and exit with unread output | Preserve partial lines, report gaps and compare live bytes with an independent final collection. A saved cursor does not prove callback effects. |
| Race a stop with natural exit zero, including a stop first seen during cleanup recheck | Preserve both facts. Explain how the framework decides whether its own deadline had already expired. |
| Run a quiet command while the target clock advances slower or faster than the controller's | Separate controller deadline, tool timeout, wait expiry and transport inactivity. A reconnect must not reset the overall budget. |

Keep the [planned disconnect example](workload-events.md#planned-disconnects)
at one decision per attempt. Use a separate framework coordinator to simulate
two sleep or hibernation transitions in one invocation. Give each a distinct
ID, verify recovery before the second grant and retain both decisions so a
replayed request cannot renew permission. Lose a grant reply, delay a health
check and block an unrelated callback. Verify that the controller observes
the end of the allowance independently of callback delivery and does not
excuse a later unrelated outage. Simulation cannot establish actual power
behavior. After a reboot, continuation requires [new authorization](adr/0056-expected-disconnects.md).

## 4. Does this also work for ordinary scripts and background tools?

Related: PROC-5, PROC-10, PROC-11, FILE-1 through FILE-4.

- Start a monitor that appends samples to a CSV and writes a final row on
  graceful shutdown. Fail the foreground test, stop only the monitor and
  check the last row after exit. Repeat with forced termination and report
  incomplete output rather than assuming the row exists.
- Start a server on the target and a client on the controller. Distinguish
  accepted launch, early exit and application readiness with a real request.
  Lose the host client before normal shutdown. Show how its parent finds
  and stops the server. Keep readiness checks out of the agent.
- Collect hundreds of small logs, a large resumable file, a missing optional
  report and an unreadable entry. Compare individual reads with a selected
  directory archive. Identify which required files arrived and what can be
  retried without downloading everything again.

## How to report the tradeoffs

For PERF-1 and PROC-12, compare short bursts, long quiet runs and noisy
concurrent tools. Compare polling with the existing completion wait, then
add file following. For short commands also measure [start with wait and
captured output](adr/0043-wait-and-output-on-start.md) in one request.
Change one variable at a time. Alternate order on
the same machine and report cold and warm runs separately. Repeat with
added network latency. Record connection reuse, containment mode and whether
the agent started or adopted the command.

Use the controller's monotonic clock to measure elapsed time from submission
to first useful output, completion notification and final collection.
Distinguish actual process exit, the recorded `finished_at` and controller
receipt. [PROC-9](adr/0016-waiting-for-completion.md) measures from
`finished_at` to receipt, not from process exit. Report cross-machine
intervals only with a common clock or an independently measured bound on
timing uncertainty. Otherwise report controller-local durations only.

Include requests, reconnects,
bytes, target CPU, memory and disk activity where available. Fewer HTTP
requests can move work onto a slow target. Earlier output alone does not
mean the test finished sooner.

For each comparison, tell us what the public client could establish, what
only the independent observer knew, and what remained unknown. Point to
existing coverage where it already answers the question. For any remaining
gap, identify the smallest change and whether it belongs in the example,
Python client or agent. Keep disruptive trials separate from ordinary tests.
