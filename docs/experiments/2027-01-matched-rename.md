# Serializing Windows renames under matched load

2027-01-01 UTC · PROC-2, PROC-5, FILE-1

**The current loop failed 75 durable writes under matched load.
Both lock scopes completed every durable write.** Each strategy handled
38,400 durable writes. Locking only the rename call let blocked writers
share the same period of contention. It still increased median atomic
burst duration in every job. This experiment changes no agent behavior.

## What we compared

The [concurrent write investigation](2027-01-windows-rename.md)
reproduced denied replacements under load. Its serialized control ran
at a different time and covered only atomic writes. Here each round
released three strategies together for the same kind of write.

| Strategy | Lock scope | When the two-second retry window begins |
| --- | --- | --- |
| Current | None | On entry to the rename loop |
| Loop | One destination mutex held through calls and retry sleeps | After acquiring the mutex |
| Call | One destination mutex held only for each `os.Rename` | Before the first lock acquisition |

All three close the temporary file before attempting replacement.
Durable writes also flush it. The [production loop](../../internal/state/listen.go)
checks time after a failed call. A call can finish after the deadline.
Neither locking strategy imposes a hard time limit.

The [workflow] used hosted Windows x86-64 runners with Go 1.27.5,
once per image with cgo disabled and once with race detection. The
[builder] generated test methods from the same production functions
at `c3e9752`. The [probe] counted attempts and timed lock acquisition
inside the full write, including temporary file preparation and cleanup.

- Each job alternated which kind went first over 12 rounds. For each
  kind, four groups each had three destinations, one per strategy.
  Assignment rotated across file names. All 96 writers started from
  one barrier. Eight writers per destination each made 25 writes.
- This gives 48 matched sets per kind and job. Sets within a round
  share the same host load. The barrier aligns release times. Faster
  destinations can finish while others still contend.
- After each burst the final bytes had to match one of that destination's
  successful writes. Each write used a distinct payload within the
  burst. No temporary files could remain. We did not sample intermediate
  contents or simulate a crash.

## Matched results

Each row covers 9,600 writes per strategy. “Retried” counts writes
with more than one attempt, including any that ultimately failed.
“Failed” counts final errors. The other columns give the 99th percentile
of full write time in milliseconds by nearest rank, including failures.
Both serialized strategies had zero retries and zero failures throughout
these ordinary bursts. All final payload and directory checks passed.

| Hosted image | Build | Write | Current retried | Current failed | Current p99 | Loop p99 | Call p99 |
| --- | --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| windows-2022 | static | Atomic | 1,644 | 0 | 276 | 275 | 272 |
| windows-2022 | race | Atomic | 1,866 | 0 | 279 | 339 | 333 |
| windows-latest | static | Atomic | 1,645 | 0 | 322 | 345 | 337 |
| windows-latest | race | Atomic | 1,956 | 0 | 388 | 469 | 457 |
| windows-2022 | static | Durable | 6,896 | 1 | 1,264 | 906 | 927 |
| windows-2022 | race | Durable | 6,741 | 9 | 1,686 | 1,339 | 1,340 |
| windows-latest | static | Durable | 7,318 | 26 | 2,114 | 1,977 | 1,972 |
| windows-latest | race | Durable | 6,879 | 39 | 4,629 | 4,952 | 5,291 |

Seven durable writes on `windows-latest` with race detection failed on
their first rename attempt. The deadline had already passed when the
loop checked the failure. A longer sleep between retries could not
have helped those writes.

### Cost of waiting

The table gives median burst duration in seconds from the first write's
start through the last write's return for each destination. The last
two columns are the longest individual write's accumulated lock wait
in seconds for each strategy, measured around mutex acquisition.

| Hosted image | Build | Write | Current | Loop | Call | Max loop wait | Max call wait |
| --- | --- | --- | ---: | ---: | ---: | ---: | ---: |
| windows-2022 | static | Atomic | 1.24 | 1.84 | 1.82 | 0.33 | 0.33 |
| windows-2022 | race | Atomic | 1.26 | 1.80 | 1.81 | 0.56 | 0.60 |
| windows-latest | static | Atomic | 1.96 | 2.95 | 2.95 | 0.44 | 0.44 |
| windows-latest | race | Atomic | 2.01 | 2.92 | 2.91 | 1.42 | 0.91 |
| windows-2022 | static | Durable | 11.11 | 10.86 | 10.83 | 1.03 | 1.00 |
| windows-2022 | race | Durable | 12.33 | 12.31 | 12.32 | 1.91 | 1.90 |
| windows-latest | static | Durable | 11.51 | 11.81 | 11.85 | 4.21 | 4.22 |
| windows-latest | race | Durable | 11.60 | 13.08 | 13.09 | 10.42 | 10.49 |

Call finished sooner than Current in just 3 of 192 matched atomic
bursts. For durable writes it finished sooner in 88 of 96 comparisons
on `windows-2022` and 8 of 96 on `windows-latest`. Current includes
failed writes, so shorter spans need not mean more successful writes.
Even with cgo disabled, 41 durable writes on `windows-latest` spent
over two seconds acquiring the Call lock and then succeeded.

## Held destination

In a separate atomic control, four writers each tried once to publish
while an ordinary reader held the destination open. After observing
the first denial, we wrote to another destination. The reader stayed
open until all four blocked writes returned. We then checked the old
bytes and directory contents and wrote again after closing the reader.

All four blocked writes failed in each case. The old bytes survived,
no temporary files remained and replacement after close succeeded.
The unrelated write completed while blocked writes were pending in
every control. Across jobs the four failures together took 2.02–2.03
seconds with Current, 8.01–8.06 seconds with Loop and 2.01–2.02 seconds
with Call. Holding the mutex during retry sleeps gave each queued
writer a fresh retry window in turn.

## Recommendation

If the agent needs serialization, prefer locking one rename call at
a time for the same destination. Leave the mutex free during retry
sleeps and keep unrelated paths independent. Do not lengthen the retry
window on this evidence.

Before changing the agent, check which writers can actually collide.
The [production callers](2027-01-windows-rename.md#production-scope)
already coordinate stop and recovery writes. A mutex around a synthetic
destination does not establish that a shared lock registry is worthwhile.
The probe assigned each destination its own mutex in advance. It did
not test registry lifetime, path aliases, separate processes writing
one path, uploads, or Windows 10. These are single hosted jobs per
image and build. The results support a choice of lock scope if needed,
without settling a production change.

The [production caller audit](../review-2027-01-rename-contract.md)
examines the ownership rules and proposes focused regression coverage.

## Reproduction

Download all four [run] artifacts and use the [analyzer] from the
experiment revision. Run `python trial/analyze.py DIRECTORY` against
their extracted parent. Each job supplies `revision.txt` and
`results.log`. The analyzer checks 297 traces per job, including the
nine control cases. The raw times are nanoseconds.

[run]: https://github.com/bhilton/remote-agent/actions/runs/53186958238
[workflow]: https://github.com/bhilton/remote-agent/blob/2e3b9e86e828b48d56155c7ca1063abe0d9b9f4e/.github/workflows/matched-rename.yml
[builder]: https://github.com/bhilton/remote-agent/blob/2e3b9e86e828b48d56155c7ca1063abe0d9b9f4e/trial/build.sh
[probe]: https://github.com/bhilton/remote-agent/blob/2e3b9e86e828b48d56155c7ca1063abe0d9b9f4e/trial/matched.go.txt
[analyzer]: https://github.com/bhilton/remote-agent/blob/2e3b9e86e828b48d56155c7ca1063abe0d9b9f4e/trial/analyze.py
