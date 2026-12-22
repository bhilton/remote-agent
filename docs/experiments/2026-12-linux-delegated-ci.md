# Cost of delegated Linux tests in CI (Q51.5a)

The [first hosted run](https://github.com/bhilton/remote-agent/actions/runs/51146771297)
on 2026-12-22 UTC added 68 seconds of Ubuntu runner time across two
parallel jobs. Windows Server 2022 finished last, 34 seconds after
Ubuntu x86-64. Keep the tests in the existing jobs. Recheck the margin
when Q51.5b expands the matrix.

| Ubuntu 24.04 | Delegated step | Whole job | Prior job median (range) |
| --- | ---: | ---: | ---: |
| x86-64 | 33 s | 204 s | 168 s (160–201 s) |
| ARM64 | 35 s | 153 s | 113 s (110–119 s) |

The CI workflow took 239 seconds from the first job starting to the
last job finishing. The five preceding successful main pushes had a
median of 229 seconds (165–408 seconds). A Windows job finished last
in every sample. Job start times and unrelated steps vary, so the
difference between workflow durations cannot isolate the added cost.

## Repeating the measurement

Use the [CI workflow](../../.github/workflows/ci.yml) on both Ubuntu
architectures. The reference run used revision `2f1f52a`. The main
pushes, newest first, were `17c844c`, `d808205`, `4a7ea8c`, `3585479`
and `9448d49`. All passed on their first attempt.

Read `gh run view <run-id> --json jobs`. Subtract `startedAt` from
`completedAt` for the delegated step and for each job. Use the earliest
job start and latest job completion for the CI span. This excludes
initial queuing and the separate vulnerability workflow.

The step includes extracting the existing archive, building three
internal test binaries, starting transient services, running the tests
and checking cleanup. In each Ubuntu job log, verify the ordinary and
root service completion messages. Each account produced seven case
passes and 18 subtest passes, including all eight concurrent controllers.
