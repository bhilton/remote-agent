# Independent recovery test cost in CI (Q99.4a)

All 36 isolated runs of [TestIndependentRecovery](../../acceptance/independent_recovery_test.go)
passed in the [hosted measurement](https://github.com/bhilton/remote-agent/actions/runs/51499332680)
at `194d7ff` on 2026-12-24 UTC. The case runs serially to keep the
same listening address across five agent starts. It exercises configured
normal and recovery modes on one host. A damaged normal request index
blocks new normal commands. Recovery can still read accessible files
and run separately authorized work with its own healthy index. Damage
to the recovery index blocks new recovery commands too.

For Q99.4b, separate guest runs exercised [shared storage](2026-12-recovery-roots.md)
and the [recovery service](2026-12-rescue-service.md). Reimaging and
physical boot fallback remain open in [Q99](../design.md#6-open-questions).

| Runner | Ordinary | Race | Portable | Estimated addition per job |
| --- | ---: | ---: | ---: | ---: |
| Ubuntu 24.04 x86-64 | 0.17 s | 0.24 s | 0.18 s | 0.59 s |
| Ubuntu 24.04 ARM64 | 0.15 s | 0.22 s | 0.16 s | 0.37 s |
| Windows latest | 0.47 s | 0.55 s | 0.36 s | 1.02 s |
| Windows Server 2022 | 0.33 s | 0.37 s | 0.32 s | 0.70 s |

Each column gives the median of three test durations. Add ordinary and
race times for each job. Include portable time only on Ubuntu x86-64,
where CI runs the entire portable suite. The other jobs select a subset
that excludes this case. Estimates exclude builds, shared setup and the
temporary measurement step. Jobs overlap and runner load varies, so the
sum across jobs cannot predict elapsed workflow time.

## Repeat the measurement

Use the [CI matrix](../../.github/workflows/ci.yml) and set `suite` to the
executable in the unpacked [portable suite](../../acceptance/bundle/README.md).
Use the same clean revision for the bundle and source tests. Run from
the repository root. Require three named passes for each command and
take the median of the three top-level durations.

```sh
CGO_ENABLED=0 go test -count=3 -v -run '^TestIndependentRecovery$' ./acceptance
CGO_ENABLED=1 go test -race -count=3 -v -run '^TestIndependentRecovery$' ./acceptance
"$suite" -test.v -test.count=3 -test.run='^TestIndependentRecovery$'
```
