# Collecting a background monitor's final CSV

2027-01-02 UTC · PROC-5, PROC-10, PROC-11, FILE-1

**Track the monitor separately, wait for it to finish and validate the
file itself.** In 12 trials the monitor exited zero without writing a
final row. In another 12 it completed the CSV before the runner escalated.
The foreground test failed in every case. Keep that failure, the monitor outcome and
the evidence verdict separate.

## Results

The [probe] ran each case three times on each of four systems. Every
stop reply still said `running`. All monitors later reported `stopped`
with reason `client`. Each row below represents 12 identical outcomes.

| Monitor behavior after notification | Escalation recorded | Monitor exit code | Final CSV |
| --- | --- | --- | --- |
| Wait for release, write final row and exit | No | 0 | Complete |
| Exit without writing the final row | No | 0 | Missing final row |
| Hang after complete sample rows | Yes | Absent | Missing final row |
| Flush final fields without the line ending and hang | Yes | Absent | Unterminated final row |
| Flush the full final row and hang | Yes | Absent | Complete |

In the first case the controller read the CSV after the monitor had
received the signal. It saw only samples. The controller then released
the writer and read the complete file after exit. This ordering makes
the risk of collecting on stop acknowledgment reproducible.

The [fixture] requires an exact header, contiguous sample numbers from
one and a single LF-terminated `final,N` row matching the sample count.
The [validator] reconstructed all 60 byte sequences. It found 24 complete
files, 24 missing the final row and 12 with an unterminated row. The
line-ending requirement belongs to this producer. A different monitor
needs its own completion rule. The unterminated case deliberately
flushed a partial record. It does not measure a kill during a write or
durability across a crash.

## Controller sequence

1. Use a fresh directory and [start the monitor directly](../adr/0017-commands-as-script-or-argument-list.md).
   Save its process ID. Wait for application readiness. Here the monitor
   installed its signal handler and flushed two samples before signaling
   readiness. A separately tracked witness answered a fresh challenge
   and could not acquire the writer's lock.
2. Run the foreground shell script as a separate command. It exited 17.
   The monitor was still running. The controller requested stop only for
   the monitor ID. The two cooperative cases used four seconds of grace.
   The hang cases used one second. All commands had a 30-second backstop.
3. Wait for a finished snapshot. As [ADR 0031](../adr/0031-stop-deadline-and-leftover-contract.md)
   explains, `stop.forced` records escalation. It cannot certify which
   action ended the writer or whether the tree drained. An unavailable
   final read leaves completeness unknown.
4. Read the CSV through the file API. The witness answered a new challenge,
   acquired the separate writer lock and returned identical bytes from
   its own local read. The controller verified the witness was still
   running with no stop request, then released it normally. All witnesses
   exited zero.

## Scope and replay

The [replay instructions][source] and [observations][data] cover Ubuntu
24.04 ARM64 in a disposable VM and [hosted trials][run] on Ubuntu 24.04
x86-64 and Windows Server 2022 and 2025. All used the installed Python
client over mutual TLS and the stock agent. Only the ARM64 trial used a
separate macOS controller. The other controllers ran on their targets.

The monitor handled [SIGTERM or console break](../adr/0014-stopping-a-process.md)
by setting a flag. Its main loop handled file I/O. On Linux the controller
also checked for confirmed cgroup cleanup before collection. Windows used
job objects and supplied no cleanup field. The witness verified release
of this single writer's lock. It cannot establish cleanup of an arbitrary
descendant tree. Windows 10 and shell-wrapped monitors remain untested here.

The existing process and file operations sufficed. Keep CSV interpretation
and the decision about whether missing data invalidates a test in the
framework.

[source]: https://github.com/bhilton/remote-agent/tree/11c9982fb4e196bd577b0f990688494d4972b644/monitor
[probe]: https://github.com/bhilton/remote-agent/blob/11c9982fb4e196bd577b0f990688494d4972b644/monitor/probe.py
[fixture]: https://github.com/bhilton/remote-agent/blob/11c9982fb4e196bd577b0f990688494d4972b644/monitor/fixture.py
[validator]: https://github.com/bhilton/remote-agent/blob/11c9982fb4e196bd577b0f990688494d4972b644/monitor/data/verify.py
[data]: https://github.com/bhilton/remote-agent/tree/11c9982fb4e196bd577b0f990688494d4972b644/monitor/data
[run]: https://github.com/bhilton/remote-agent/actions/runs/53233966562
