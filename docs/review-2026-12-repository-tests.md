# REPO-1b — Tests, examples, experiments and fixtures

Reviewed [085ebf4](https://github.com/bhilton/remote-agent/commit/085ebf4f7c7642df978e9a45c6c3a8ffa429fb25)
against [QA-1](design.md) and the [acceptance strategy](adr/0022-acceptance-harness.md).
Keep the reviewed files. A test missing from an ordinary local run
can still protect a release, a platform branch or a deployment decision.

## Which tasks depend on these files?

All 252 tracked Go test files appeared in `go list` test inputs across
the four build targets and the `acceptance_bundle` tag. Build selection
alone cannot establish that opt-in tests ran.

| Files | Consumer and reason to keep them |
| --- | --- |
| Go tests in `client` and `internal` | Package tests cover failure paths and platform details that black-box checks cannot inject. The three [testproc](../internal/testproc/) files let detach, runner and tracker tests wait for real descendants, including Windows executable release. |
| [Acceptance suite](../acceptance/) | Source tests exercise the API, inspect sources, install wheels or coordinate guest failures. The [portable builder](../acceptance/bundle/) runs import and dependency checks on the host before compiling the target suite. Its shell controls exercise a target without Go and check delegated service cleanup before teardown. |
| [testprog](../acceptance/testprog/), [limavm](../acceptance/limavm/), [tlsfixture](../acceptance/tlsfixture/) | The portable suite needs a target-native command helper. Host recovery and the reboot probe share VM control. Acceptance and performance tests share credential generation. |
| [Python tests](../python/tests/) and [controller](../examples/controller/) | Pytest exercises source packages. [TestPythonClient](../acceptance/python_client_test.go) installs a wheel and runs the consumer and examples outside the workspace import environment. Run pytest separately per project to isolate same-named modules. |
| [Original workload](../examples/workload/README.md) | The Go executor and Python framework share success and timeout event fixtures. The installed scripts exercise the fixed event contract, delayed starts and restarts. Release qualification still invokes this example. |
| [Prepared workload](../examples/workload/reference/), [driver](../examples/workload/prepared.py) and [evidence](../examples/workload/prepared_evidence.py) | The separate SDK and concurrent plugin exercise operation isolation. The [real runtime and controller trials](experiments/2026-12-workload-framework.md) require a publisher and outer owner. Ordinary tests alone do not qualify that path. |
| [Installation](../examples/installation/) and [release tests](../scripts/) | The [installation workflow](../.github/workflows/verify-installation.yml) fetches both helper scripts by workflow revision to verify an already published release. Run their tests and the release controls with `make check-release` from a clean checkout. |
| [Performance](../experiments/perf/) and [reboot](../experiments/reboot/) | The [performance workflow](../.github/workflows/perf.yml) supports repeated M4 measurements. The [VM preflight](experiments/2026-12-ubuntu-reboot.md) checks the disruption mechanism separately from agent recovery. Its unit test uses fake commands. |

All 55 [experiment reports](experiments/) have readers in the plan,
design or decision records. Retain the reports and commit-pinned probes.
For example, the [fixture publisher](../examples/workload/reference/README.md#build-the-sample-on-the-publisher)
is needed to repeat the two-project preparation check.

Built portable archives for macOS ARM64, Ubuntu ARM64 and Windows
x86-64. Checked membership, revision and contract bytes against the
reviewed checkout. The macOS archive passed `TestAgentDescribesItself`
and `TestFrameworkWorkflow` in developer mode and over mutual TLS.

The `remove:PATH` step in [testprog](../acceptance/testprog/main.go)
has no direct caller in the reviewed tree. The helper ships in portable
archives. Check external scripts before retiring a documented step.

## Fixture boundaries

Keep [process fixture attributes](../acceptance/testdata/processes/.gitattributes)
scoped to saved generations. With `core.autocrlf=true` all 31 baseline
files matched the source bytes, including eight empty captures. The
adjacent README converted to CRLF. [Cursor fixtures](../internal/follow/testdata/compatibility/)
encode positions and tokens as JSON. The [event test](../examples/workload/executor/main_test.go)
normalizes line endings in the checked-out expectation. Neither needs
a repository-wide text rule. Both [historical readers](state-compatibility.md)
passed on macOS. This leaves the deployment gate in place.

## Build outputs

Building the reference command in an isolated checkout exposed three
untracked binaries. The Go default name is `reference` at the root or
inside its package. The documented build writes `workload` at the root.
The tracked-file check cannot see untracked outputs. Keep ignore rules
anchored at those locations so unrelated sources stay visible.

To repeat the check, build each command returned by
`go list -f '{{if eq .Name "main"}}{{.ImportPath}}{{end}}' ./...`
separately from the checkout root. Also run
`go build -o workload ./examples/workload/reference` and
`go -C examples/workload/reference build .`. Verify the patterns with
`git check-ignore -v`. In a disposable copy, replace each new binary
with a directory containing a source file. Each file must be visible
and `git ls-files -ci --exclude-standard` must print nothing.
