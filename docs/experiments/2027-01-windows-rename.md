# Windows rename failures during concurrent writes

2027-01-01 UTC · PROC-2, PROC-5, FILE-1

**Concurrent same-path writes reproduced the CI failure under load.**
The unchanged test failed in one of four loaded jobs. The other jobs
and the isolated runs passed. Keep the stress test and the current
retry budget while evaluating a fix. This investigation changes no
runtime behavior.

## Original observation

In [the first CI attempt][failure] on Windows Server 2025,
`go test -race ./...` reported one failed rename in
[`TestWriteFileFromSeveralGoroutines/atomic`](../../internal/state/rename_stress_test.go).
Eight goroutines each wrote the same path 25 times. Each write used a
separate temporary file. There was no test reader until the writers
finished. Replacement returned “Access is denied”. The subtest took
8.17 seconds overall. The [unchanged rerun][rerun] passed.

The [retry loop](../../internal/state/listen.go) checks a two-second
deadline **after** a failed call, sleeping 20 ms between attempts. One
slow call can consume the budget. The original log gives neither the
number of attempts nor the time spent inside the failing call. The
[stop publication trial](2026-12-stop-publication.md) concerned a reader
failing to open a record during a successful rename.

## Reproduction

The [workflow] used Go 1.27.5 on hosted Windows x86-64 with race detection
and separately with cgo disabled. Each job first repeated the unchanged
atomic subtest 12 times in isolation. The [probe] then ran 12 rounds per
case with fresh directories and rotated the order of the four cases.

- **Shared** used eight writers and one destination. **Distinct** gave
  each writer a destination in the same directory.
- **Serial** took one mutex around the entire shared rename loop, leaving
  temporary writes concurrent. **Durable** used the shared destination
  and flushed each temporary file before closing it, without the mutex.
- Each round made 200 writes. We checked the final bytes of each file
  against the possible complete payloads and checked for temporary files
  after all writers returned. There was no continuous reader.
- [Instrumentation][patch] kept the production retry logic. The [trace]
  records time around each rename and its error code, grouping attempts
  by temporary name. Its collection lock follows the syscall. Tracing can
  perturb scheduling. Durations from first call to last return include
  retry sleeps and exclude time waiting to enter the serial control.

## Isolated writers and held readers

All 48 unchanged subtests passed in the [isolated run][isolated]. The
longest took 0.30 seconds. Each cell below counts **writes requiring at
least one retry out of 2,400**, regardless of the number of attempts.
All failed calls returned Windows error 5. All writes eventually
succeeded. Both the byte and directory checks passed.

| Hosted image | Build | Shared | Distinct | Serial | Durable |
| --- | --- | ---: | ---: | ---: | ---: |
| windows-2022 | cgo off | 327 | 0 | 0 | 765 |
| windows-2022 | race | 213 | 0 | 0 | 801 |
| windows-latest | cgo off | 194 | 0 | 0 | 726 |
| windows-latest | race | 277 | 0 | 0 | 747 |

The longest shared atomic replacement spanned 436 ms. Concurrent
replacement of the same name can encounter transient access denials
even with no application reader. The race detector was unnecessary to
observe them.

We also held the destination open across a single atomic write. In all
four jobs holding either an ordinary handle (`os.Open`) or a handle from
[`fileio.Open`](../../internal/fileio/open_windows.go)
with delete sharing led to error 5 through the two-second window.
The old bytes remained, no temporary file remained and the next write
after close succeeded. Sharing delete access lets readers open a record
during publication. It does not guarantee that this replacement will
succeed while a reader holds the destination. Closing an ordinary
reader after 200 ms yielded ten failed attempts followed by success
in each job. These controls establish a way to exhaust the retry
window. They do not identify a reader in the original CI run.

## Concurrent load reproduced the failure

The [second workflow][parallel] started four copies of the unchanged
race test binary and four of the instrumented race binary together in
each job. Each copy used its own temporary directories. No test process
wrote to another's files. Each hosted image ran two jobs. This added
filesystem load without trying to recreate the full CI package mix.

| Hosted image | Unchanged atomic subtests failed | Traced shared atomic writes failed | Traced durable writes failed |
| --- | ---: | ---: | ---: |
| windows-2022 | 0 / 96 | 0 / 19,200 | 0 / 19,200 |
| windows-latest | 6 / 96 | 0 / 19,200 | 8 / 19,200 |

The [loaded run][loaded] collected failures as data. Its green jobs
indicate completed probes. Read the individual `stock*.log` files for test
outcomes and `probe*.log` for per-attempt results.

- All unexpected writer failures were in `rename-windows-latest-2`. The six failing
  unchanged subtests took 6.28 to 14.93 seconds and reported 16 denied
  renames in total. No mixed final payload or leftover file was reported.
- All eight traced failures were in round zero of the durable case.
  Each temporary name had 3–7 calls, all returning error 5 over a span
  of 2.01–2.56 seconds. Each included a call lasting at least 1.43
  seconds. During each span, 4–19 other successful renames of the same
  destination started and finished. A writer can exhaust its budget
  while others make progress.
- Neither distinct destinations nor serialized atomic replacements
  needed a retry in 38,400 writes each. The cases ran at different
  times, and we did not serialize durable writes. These observations
  do not establish that a lock would have prevented the failures.

To check the counts, group each `TRACE` row's calls by `Source`.
`Start` and `End` are nanoseconds relative to the case start. Count a
write once if it took multiple calls and count a final failure only if
the last code is nonzero. Filter to the four writer cases to exclude
the intentional reader failures. The original CI job had no such trace.
The same error under load does not identify its exact cause.

## Production scope

The eight-writer stress case exercises the state helper's concurrency
guarantee. The [agent](../../internal/agent/agent.go) holds the state lock
before publishing `listen.json`. The [stop writer](../../internal/tracker/stop.go)
holds `stopMu` across the check and publication of the first request.
[Recovery](../../internal/tracker/settle.go) rereads the process under
the runner lock before recording a missing runner's outcome. A failed
stop publication cannot confirm a stop. The framework must still
reconcile the process.

[File uploads](../../internal/files/content.go) also use this rename
loop and can target the same destination. The probe did not exercise
HTTP uploads, directory moves, processes competing across a shared
path or Windows 10.

## Recommendation

Compare same-destination serialization with the existing loop under
matched load for both atomic and durable writes. Measure waiting time
as well as errors. Keep unrelated destinations independent. A global
lock could let one held file delay stop publication for another command.
A longer retry window also delays reporting a persistent failure. Neither
change follows from these measurements alone. Keep this follow-up
separate from any change to concurrent upload behavior.

The [matched serialization experiment](2027-01-matched-rename.md)
compares lock scopes for atomic and durable writes under concurrent load.

[parallel]: https://github.com/bhilton/remote-agent/blob/796c2580b6360634dddd73699d0ece5861f2560a/.github/workflows/rename.yml
[loaded]: https://github.com/bhilton/remote-agent/actions/runs/53177308620
[failure]: https://github.com/bhilton/remote-agent/actions/runs/53174918493/job/164665220971
[rerun]: https://github.com/bhilton/remote-agent/actions/runs/53174918493/attempts/2
[workflow]: https://github.com/bhilton/remote-agent/blob/612a6f4126c8541d373aaa18b2853201c60b56a2/.github/workflows/rename.yml
[probe]: https://github.com/bhilton/remote-agent/blob/612a6f4126c8541d373aaa18b2853201c60b56a2/trial/probe.go.txt
[patch]: https://github.com/bhilton/remote-agent/blob/612a6f4126c8541d373aaa18b2853201c60b56a2/trial/instrument.sh
[trace]: https://github.com/bhilton/remote-agent/blob/612a6f4126c8541d373aaa18b2853201c60b56a2/trial/trace.go.txt
[isolated]: https://github.com/bhilton/remote-agent/actions/runs/53176968255
