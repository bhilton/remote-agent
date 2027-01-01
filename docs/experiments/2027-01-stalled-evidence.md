# Control while evidence collection stalls

2027-01-01 UTC · PROC-3, PROC-5, PROC-9, LOG-1, LOG-2

**Control remained usable in all eight stalled trials.** The parent
observed four natural exits with code zero and no stop, and four forced
client stops after controller expiry. All four healthy controls also
passed. Every stalled evidence worker required termination. The command
record alone could not establish callback delivery.

## Results

Milliseconds on hosted x86-64 runners, rounded to the nearest millisecond.
The first two timing columns show both stalled observations. Stop timing starts
on entry to the client stop call and ends when supervision returns a
finished snapshot. It includes transport and scheduling.

| Host | Plugin success check to observed natural exit | Stop to observed completion | Healthy stop to observed completion |
| --- | ---: | ---: | ---: |
| Ubuntu 24.04 | 31, 38 | 32, 33 | 678 |
| Windows Server 2022 | 41, 43 | 33, 40 | 26 |

In the stalled runs, stop dispatch was within 8 ms of the controller
deadline. Both active readers advanced by over 5 MB each between the
start gate and plugin success. All live file bytes matched final
collection. In three Windows runs the live stdout reader left a tail
of 16 to 81,976 bytes for finite collection. All final stdout reads
matched the entire numbered file. The 678 ms healthy observation
remains unexplained. These small samples cannot establish the cost of
a stalled reader or a bound on stop latency.

The parent reaped each stalled worker in 500–511 ms including its
deliberate 500 ms wait. It launched the base interpreter with the
installed packages and matched the worker's own PID to the child handle
before releasing the tools. A separate Windows check using the virtual
environment launcher found a distinct interpreter PID. Its handle
signaled within 500 ms of reaping the killed launcher on this host.
Check the actual worker when testing a watchdog.

## What had to overlap

The probe composed the example's [supervisor](../../examples/workload/supervision.py),
[observer](../../examples/workload/observer.py) and
[callback delivery](../../examples/workload/callbacks.py). It used the
installed Python 3.14 client wheel over loopback mutual TLS. The parent
kept process control and two live streams. A separate evidence process
used its own clients. Local markers synchronized the fixture and observers.

1. The command published two sample events and repeatedly wrote the same
   numbered binary block to a file and stdout. The evidence process
   validated both live events. Its first callback waited forever. Another
   thread held a second follow of the busy file open after its first data.
   Healthy controls let both return.
2. The parent waited for both entry markers, entry into callback shutdown
   and data on both active streams. Only then could the fixture launch the
   unchanged [reference plugin](../../examples/workload/reference/plugin.py)
   with the installed SDK, sample dependency and Go `workload exec`.
   Both byte counts had to increase at a checkpoint after A’s child started
   and again by plugin success, with the command still running at both checks.
3. For natural exit the parent released the fixture after plugin success.
   For expiry the fixture kept writing. A two-second pause **before POST**
   spent part of the controller's 12-second budget. The runner received
   the same 12-second timeout later. Both streams had to advance again
   before stop. The supervisor had to observe completion before even the
   earliest possible runner timeout. Grace was zero.
4. A separate GET had to agree with the supervisor on process ID, request
   ID, arguments, timeout and terminal outcome. A fresh file collection
   from zero had to equal the local file. A fresh stdout read had to match
   that file up to one trailing block because a kill can split the writes.
   The active file reader had to consume a cursor-only batch after
   supervision and match the entire file. Live stdout had to be a prefix
   of final stdout. Both readers checked contiguous offsets.
5. The parent checked the stalled worker was still alive after collection,
   gave it another 500 ms, then killed it and bounded the reap at five
   seconds. Healthy workers had to exit normally with both callbacks
   delivered and the second reader returned.

## A quiet file can strand shutdown

The [Ubuntu pilot stack trace][trace] caught a bug in the probe, even
with healthy callbacks. The loop checked its shutdown flag only when
it yielded data. If it consumed the final bytes before the flag was set,
it could discard cursor-only batches forever. The reader was waiting
for another frame and the parent was joining the thread pool. A timeout
on a future did not bound the pool's subsequent shutdown. A [Windows
pilot][pilot] also exceeded its watchdog after reporting a terminal
observation. Without that stack trace its cause remains uncertain.

Check for shutdown on quiet batches too. The probe deliberately waits
for one after completion so a last burst of data cannot hide the bug.
For a stalled connection, use the client's cancellation mechanism and
keep an outer watchdog independent of thread shutdown.

## Framework implications

Keep the request identity, monotonic deadline and stop authority in the
parent. Record the terminal observation before waiting for optional
evidence. If callbacks can hang, run them in a disposable process and
budget its shutdown within the overall watchdog. A thread join alone
cannot enforce that budget. Preserve unknown delivery separately from
command success. Reconcile external effects by attempt and sequence
before considering replay.

This tests application stalls. It does not establish a blocked kernel
write, follower capacity, behavior after network loss or a latency target.
The fixture supplied the events and held the command open after the tools
finished. It exercised neither preparation nor a full `run_remote()`
verdict. The example's [callback contract](../workload-events.md#framework-callbacks)
still allows an indefinite join.

## Reproduction

Use the [scratch workflow][workflow] and [probe][probe] on disposable
hosted x86-64 runners with agent and executor sources from `24bbbcd`,
client wheel `v0.1.69`, a delegated Linux service or an enclosing Windows
job. Each [run] artifact identifies the revision. In `rows.jsonl`, indices
0–1 are controls and 2–5 are stalled. Odd indices expire. Times are in
seconds from supervision entry except `reap`, which is elapsed time at
worker shutdown. Count pairs are file and stdout bytes, in that order.

[run]: https://github.com/bhilton/remote-agent/actions/runs/53207330066
[workflow]: https://github.com/bhilton/remote-agent/blob/cca01ac91f2686ff12ae30b2cd8f1d77d2cd6e0a/.github/workflows/stall.yml
[probe]: https://github.com/bhilton/remote-agent/blob/cca01ac91f2686ff12ae30b2cd8f1d77d2cd6e0a/stall.py
[trace]: https://github.com/bhilton/remote-agent/actions/runs/53207033567/job/164767006646
[pilot]: https://github.com/bhilton/remote-agent/actions/runs/53206094486/job/164764037578
