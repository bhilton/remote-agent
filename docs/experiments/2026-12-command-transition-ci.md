# Command transition test cost in CI (Q99.2b)

The [hosted run](https://github.com/bhilton/remote-agent/actions/runs/51378821209)
at `38aabca` on 2026-12-23 UTC measured about nine seconds of added
test execution across four parallel jobs. The largest estimated addition
to a single job was 3.73 seconds on Windows Server 2022. Keep the matrix
in the ordinary acceptance suite. These measurements set no time limit.

| Runner | Ordinary | Race | Portable | Estimated addition per job |
| --- | ---: | ---: | ---: | ---: |
| Ubuntu 24.04 x86-64 | 0.36 s | 0.50 s | 0.37 s | 1.23 s |
| Ubuntu 24.04 ARM64 | 0.44 s | 0.61 s | 0.44 s | 1.05 s |
| Windows latest | 1.38 s | 1.62 s | 1.51 s | 3.00 s |
| Windows Server 2022 | 2.20 s | 1.53 s | 1.26 s | 3.73 s |

Each timing is the median of three isolated runs of the six cases in
[`TestProcessTransition`](../../acceptance/process_transition_test.go).
All 216 subtest executions passed. Each job runs ordinary and race tests.
Only Ubuntu x86-64 also runs the full portable suite. The other portable
jobs select a smaller set, so their estimates exclude the portable column.

The test runs serially to keep other acceptance cases from taking its
port during replacement. The estimates sum test durations and exclude
building the suite, shared startup and the temporary measurement step.
Other Go packages and jobs run concurrently. Runner load, scheduling and
the last job to finish can vary, so these sums cannot predict the change
in elapsed workflow time.

## Repeat the measurement

Use the same Go version and runner matrix as [CI](../../.github/workflows/ci.yml).
Run the following from the repository root after building and unpacking
the portable suite. Set `suite` to the path of the unpacked test executable.

```sh
CGO_ENABLED=0 go test -count=3 -v -run '^TestProcessTransition$' ./acceptance
CGO_ENABLED=1 go test -race -count=3 -v -run '^TestProcessTransition$' ./acceptance
"$suite" -test.v -test.count=3 -test.run='^TestProcessTransition$'
```

For each command verify three passes per scenario and take the median
of the three top-level test durations. The [Q79.1 experiment](2026-12-target-continuity.md)
describes the original failure. The regression cases control which
requests reach the first agent and configure recovery on the same host.
They do not induce a network outage, reboot a guest or reimage a disk.
