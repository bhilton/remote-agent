# Waiting for completion on Windows Server 2022

2026-12-29 UTC. PROC-9, [ADR 0016](../adr/0016-waiting-for-completion.md)
and [ADR 0029](../adr/0029-runner-lock-and-control-files.md).

## Original observation

The [first CI attempt](https://github.com/bhilton/remote-agent/actions/runs/52414696401/job/162135144934)
at `532e290` returned exit code 5 as expected. The TLS client received it
1.0863942 s after `finished_at`, 1.5910502 s after the wait began.
The test releases the command after 500 ms. The total elapsed time uses
the client's monotonic clock, while the finish timestamp is serialized
UTC truncated to milliseconds. Both measurements are consistent with
a genuine delay. The original log has no timings between these points.
The [rerun](https://github.com/bhilton/remote-agent/actions/runs/52414696401/job/162137742967)
passed. This was the ordinary Go suite, before the installed Python wheel
runs. The merge changed Python and documentation only.

## What the clock covers

1. [The runner](../../internal/runner/supervise.go) waits for the command,
   handles any leftover children, then timestamps the exit. The clock for
   the acceptance assertion starts here.
2. [Runner teardown](../../internal/runner/runner.go) closes the command
   tree and appends the outcome to [the journal](../../internal/process/journal.go).
   The append writes one line and calls `File.Sync` before returning.
   In Go 1.27.5 on Windows that call reaches `FlushFileBuffers`. The
   journal and runner lock close before the runner exits.
3. [The agent](../../internal/tracker/start.go) waits for the runner OS
   process, reads the records and logs completion. Only then does
   `changes.disown` wake [the waiting request](../../internal/tracker/wait.go).
   The 250 ms fallback poll is for adopted runners. This test starts
   the command through the same agent that receives the wait.
4. The waiter reloads the records and answers. The [test](../../acceptance/process_wait_test.go)
   times through the checked client's return, including response validation.

## Hosted probes

Each run used three hosted windows-2022 jobs with CGO disabled. The
diagnostic branch retained the one-second assertion and exit code check.
It measured the runner's final write and flush, runner exit as seen by
the agent, record loading, notification, wait entry and return, first
response byte and client return. The flush duration uses the runner's
monotonic clock. The client also timed gate release to return with its
own monotonic clock. Some agent stderr samples were incomplete, so only
available stages are used. The diagnostic jobs collect timings after test
failures. Their green status alone does not indicate passing assertions.

- [Initial probe](https://github.com/bhilton/remote-agent/actions/runs/52416538709)
  (`1e5a7af`) recorded 1,884 waits. Nine exceeded one second, all in
  developer mode on one host with 16 parallel trials. All nine final
  journal flushes alone exceeded one second (1,009–1,229 ms). Gate-to-answer
  wall and monotonic intervals differed by at most 13 microseconds in
  those cases. A separate shell-script test failed on all three hosts in
  the Bash suite phase. The logs did not retain its diagnostic. The subsequent runs
  used PowerShell as in CI.
- [Independent lookup](https://github.com/bhilton/remote-agent/actions/runs/52417108804)
  (`3a2c135`) recorded 2,592 waits. The slowest TLS wait was 961 ms,
  including 957 ms in the flush. A second lookup 200 ms after gate
  release returned at the end of that flush.
- [Concurrent observers](https://github.com/bhilton/remote-agent/actions/runs/52417735914)
  (`882acec`) recorded 4,512 waits. In job 1, suite trial 0 over TLS,
  the wait took 865 ms with 860 ms in the flush. Starting around 200 ms
  after release, an independent agent inspection took 4 ms, a direct
  open of `runner.ndjson` took 660 ms and another process lookup took
  662 ms. The lookup returned a finished record. A second request
  cannot be assumed to bypass the filesystem delay.

## TLS reproduction and controls

The [four-writer run](https://github.com/bhilton/remote-agent/actions/runs/52418379305)
(`22b8260`) and [32-writer run](https://github.com/bhilton/remote-agent/actions/runs/52419000997)
(`fb1e22a`) each ran the suite before adding background writers.
The latter ran eight parallel tests with repeated PROC-9 trials.
Four of the 960 waits in that suite phase crossed one second. Two
were TLS and two were developer mode. The extra writers were absent.

| TLS suite trial | Finish to client | Final Sync | Sync return through runner cleanup | Cleanup to client |
|---|---:|---:|---:|---:|
| Job 3, trial 153 | 1,052.3 ms | 1,035.3 ms | 3.4 ms | 13.3 ms |
| Job 2, trial 105 | 1,369.4 ms | 809.2 ms | 556.4 ms | 3.6 ms |

Less than 0.4 ms elapsed from the recorded finish to entering Sync
in each row. Cleanup is measured through the timestamp taken after
closing the journal and runner lock. It includes scheduling delays
and does not distinguish the two closes.

Both wait requests reached the tracker about 500 ms before gate release.
In trial 153, an independent inspection took 20.9 ms, opening the journal
took 843.4 ms and the second process lookup took 852.7 ms. In trial 105
the second lookup saw completion about 583 ms before the original wait
returned. A fresh lookup can see a finished record during teardown, but
can itself block behind journal I/O. The agent does not need a TLS retry
or a new request to deliver the original response.

After the suite, each job ran 96 TLS trials at parallelism eight before,
during and after a separate write workload in the test temporary directory.
The writers rewrote and flushed their own files. Each host wrote 2,304 MiB
in either configuration (4 × 12 × 48 MiB or 32 × 6 × 12 MiB). The two
runs used different hosted machines and different flush counts. Compare
each loaded phase with its own adjacent controls. Each row pools three
hosts and uses the nearest-rank 95th percentile.

| Writers | Phase | p95 wait | Maximum wait | Over 1 s |
|---|---|---:|---:|---:|
| 4 | Before | 56 ms | 101 ms | 0/288 |
| 4 | During | 263 ms | 365 ms | 0/288 |
| 4 | After | 71 ms | 501 ms | 0/288 |
| 32 | Before | 60 ms | 92 ms | 0/288 |
| 32 | During | 787 ms | 2,454 ms | 9/288 |
| 32 | After | 65 ms | 86 ms | 0/288 |

All nine loaded failures occurred on one host. Eight spent more than
two seconds in Sync. One spent 486 ms in Sync and 623 ms in cleanup.
Across the eleven TLS failures in this run, client elapsed time from
gate release agreed with wall time over that interval to within 5 µs.
The first response byte arrived within 0.7 ms of client completion.

## Finding and limits

The timed path waits for durable journal I/O and runner termination
before waking a pending waiter. Those operations can use the entire
PROC-9 budget even when the exit code is known and the agent can answer
other requests. The same behavior was observed with and without TLS.
The original failure is consistent with this mechanism. Its exact
breakdown and the reason the underlying hosted storage stalled cannot
be recovered from the original log. No change to the timing contract,
notification mechanism or durability policy was tested.

[ADR 0016](../adr/0016-waiting-for-completion.md) retains the one-second
target under normal conditions. In the parallel suite,
[TestWaitForCompletion](../../acceptance/process_wait_test.go) checks
that one pending request returns the expected outcome. Its 10 s watchdog
expires before the 30 s server timeout could mask a lost notification.

[ADR 0022](../adr/0022-acceptance-harness.md#completion-latency-proc-9)
requires [TestProcessCompletionLatency](../../acceptance/process_wait_test.go)
to [run alone](../../acceptance/bundle/README.md#qualify-completion-latency)
on an idle target with responsive storage, a stable clock and loopback
networking. Each of five samples per mode must take 0 to 1 s from
`finished_at` to client receipt.
