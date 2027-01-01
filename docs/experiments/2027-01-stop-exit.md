# A stop racing a successful exit

2027-01-01 UTC · PROC-5, PROC-6, PROC-9, PROC-11, QA-1 · Q103

**A zero exit can coexist with a stop request and an expired controller
deadline.** Preserve all three facts. A confirmed empty cgroup establishes
cleanup. It cannot rule out an in-flight stop becoming visible later.

The [probe] ran each of twelve cases five times on a disposable Ubuntu
24.04 ARM64 guest with cgroup v2 delegation. Each ordering produced the
same result in all five repeats. These are controlled orderings, not
estimates of how often a race occurs. The macOS controller used the
installed Python 3.14 client over mutual TLS.

## Stock agent

All 20 commands returned code zero. All eventually had confirmed cleanup.
The table shows the agent outcome and the independent controller decision.

| When the client requested stop | Outcome | Recorded stop | Controller expired |
| --- | --- | --- | --- |
| Only after completion | exited | No | No |
| While the command handled signals | stopped | Yes | No |
| After root exit during child cleanup | exited | Yes | No |
| At controller expiry during child cleanup | exited | Yes | Yes |

The active command acknowledged termination and exited zero. In the
other cases the root exited zero after starting a child. Its child
acknowledged the runner's cleanup signal and waited for release. This
extends the [existing acceptance case](../../acceptance/process_stop_test.go)
to zero exit and a real controller deadline. The child reached its
final marker and the runner reported one leftover. No recorded client
stop required force. A repeat stop after completion preserved the first
request time. A first stop after completion created no record.

The [supervisor](../../examples/workload/supervision.py) sets an absolute
monotonic deadline before submission. In the expiry case the child
acknowledged cleanup before the two-second budget elapsed. The probe
held it until the supervisor requested stop. The runner had already
seen natural exit and continued the original grace period under
[ADR 0031](../adr/0031-stop-deadline-and-leftover-contract.md).
The supervisor accepted the finished snapshot after its deadline,
during reconciliation. It compares its own clock at observation with
the deadline, without comparing agent timestamps or restarting the budget.

## Stop first visible during cleanup

A second build used two [test gates][overlay] to order real calls and
filesystem writes. The first paused [stop](../../internal/tracker/stop.go)
after checking that the process was unfinished and before writing the
request. The second paused the [runner](../../internal/runner/runner.go)
after appending the final outcome while holding the runner lock.
The client delayed returning from its start wrapper until that append
so the first wait read the published outcome. A wait already asleep
can instead wake on runner exit. The gates changed timing only.

In all 40 observations the first finished snapshot said `exited`, zero,
no leftovers, no stop and `unconfirmed` cleanup. The controller deadline
had not expired. The probe then varied when the pending stop could
publish. Each recheck used the same process and request, arguments,
timeout, outcome and exit code. A separate GET after gate release
verified confirmed cleanup and the original stop whenever requested.

| Ordering | Stop on cleanup reads | Effective cleanup | Prepare admitted run | Event example success |
| --- | --- | --- | --- | --- |
| No stop | No | confirmed | Yes | Yes |
| Stop published before first recheck | Yes | confirmed | No | Yes |
| Same stop, runner lock held past recheck budget | Yes | unconfirmed | No | No |
| Stop published after last recheck, before returning to caller | No | confirmed | Yes | Yes |

The [reference controller](../../examples/workload/prepared.py) uploaded
a [stand-in][fixture] that wrote valid readiness evidence. Its run phase
only marked admission and exited one. Admission here says nothing about
a successful run. The [event example](../../examples/workload/remote.py)
used a separate zero-exit command with preloaded passing event and artifact
evidence. The comparison exercises two controller policies independently.

- When a confirming read included the stop, preparation reported
  `stop recorded during cleanup`. The event example used only the cleanup
  status and returned success. Its returned process still showed no stop.
- When the one-second recheck budget expired, every intermediate GET
  showed the stop. The helper returned the first snapshot. Both examples
  withheld success because cleanup remained uncertain. Neither result
  exposed the observed stop.
- When publication happened after the last read, the stop response
  already included the stop before the wrapper returned. Neither example
  owned that separate caller's pending request. Neither could infer it
  from the snapshots. Another GET would move this race to a later point.

## Q103 follow-up

The tables above describe the original [probe] at its pinned revision.
The [Q103 decision](../adr/0055-workload-example.md#stops-during-cleanup-q103)
keeps the first matching stop in `observed_stop` independently of cleanup.
The [replay] checked that field across five repeats of each ordering and
preserved the outcomes and admission decisions above. Both examples
reported the stop in all ten cases where the cleanup budget expired.
Neither reported a stop published only after the final read.
Use the replay probe with the checkout implementing Q103. Compare
`observed_stop` with `recheck_stop` in `q103.jsonl` for the gated cases.

If local cancellation must prevent a subsequent phase,
have the framework serialize its cancellation decision with admission
before sending the stop. Independent callers need coordination for that
guarantee. This experiment establishes no need to change the agent API.

## Reproduction

Use the [source and rows][source] based on `3ac2b49`. Install that
checkout's wheel in a fresh controller environment. In a separate scratch
directory run `overlay.py` with the checkout path and generate credentials
with [the installation helper](../../examples/installation/generate_credentials.py)
into `creds`. Cross-build the static Linux ARM64 agent as `stock`, then
as `gated` with Go's `-overlay` pointing at the generated `overlay.json`.
Build `./acceptance/testprog` for the same target.

Use a private `/tmp/phase` in a disposable guest. Place the binaries,
two generated agent configurations and `creds/agent` there. Run each
agent with its own configuration from that directory in a separate
delegated service as the same ordinary user. Forward guest loopback
ports 47326 and 47327 to the same local ports. Run `probe.py <checkout> 5`
beside the `prepare` fixture and `creds/controller`. Compare the JSON lines
by mode and kind. Rows without a kind use the stock agent. In the other
rows `success` describes preparation or the event example, and `commands`
counts submissions. The gates deliberately extend short intervals and
do not measure production latency or Windows behavior.

[source]: https://github.com/bhilton/remote-agent/tree/4611e5e5f64613fce979bdc59c5a54970071081b/stop-exit
[probe]: https://github.com/bhilton/remote-agent/blob/4611e5e5f64613fce979bdc59c5a54970071081b/stop-exit/probe.py
[overlay]: https://github.com/bhilton/remote-agent/blob/4611e5e5f64613fce979bdc59c5a54970071081b/stop-exit/overlay.py
[fixture]: https://github.com/bhilton/remote-agent/blob/4611e5e5f64613fce979bdc59c5a54970071081b/stop-exit/prepare
[replay]: https://github.com/bhilton/remote-agent/tree/39b3bd97462f4d23531cde71067918eb352ba89e/stop-exit
