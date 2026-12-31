# Python submission recovery test cost in CI (Q99.3)

The [hosted run](https://github.com/bhilton/remote-agent/actions/runs/51403882645)
at `ca1b748` on 2026-12-23 UTC measured about 17 seconds of added test
execution across four parallel jobs. The two real HTTPS disconnect cases
accounted for most of the cost. They verify different outcomes after
the original command ran and its reply was lost.

| Runner | Retained state | Independent state | 32 Python cases | Estimated addition per job |
| --- | ---: | ---: | ---: | ---: |
| Ubuntu 24.04 x86-64 | 0.97 s | 1.05 s | 0.065 s | 2.09 s |
| Ubuntu 24.04 ARM64 | 1.01 s | 1.16 s | 0.069 s | 2.24 s |
| Windows latest | 3.02 s | 3.02 s | 0.091 s | 6.13 s |
| Windows Server 2022 | 3.16 s | 3.16 s | 0.127 s | 6.45 s |

Each component is the median of three isolated samples. The job estimate
sums the three medians because the tests run sequentially. All 24 HTTPS
cases and 384 Python cases passed. The estimates exclude shared build,
collection and interpreter startup costs, changes to existing assertions,
and the temporary measurement step itself. Randomized retry delays and
runner load affect the timings. The jobs overlap, so their sum does not
predict elapsed workflow time.

## What the cases exercise

The [HTTPS cases](../../acceptance/controller_submission_test.go) kill the
agent during a waiting POST after observing the running helper. They keep
the address and credentials fixed and start another agent configured for
recovery. With retained state the controller recovers the original process
and output. With independent state the replacement refuses the retry.
The controller reports uncertainty and exits 2. A marker outside both
state directories records one execution in either case. These cases
exercise the Python CLI on one host without rebooting or reimaging it.

## Repeat the measurement

For a current measurement, use the [CI runner matrix](../../.github/workflows/ci.yml)
and the [Python development prerequisites](../../python/README.md#development).
Run from the repository root. The [integration test](../../acceptance/python_client_test.go)
installs the wheel and runs the example CLI against real agents.
The CLI owns the retry policy. Each client call makes one attempt.

```sh
CGO_ENABLED=0 PYTHON_CLIENT_INTEGRATION=1 go test -v -count=3 \
  -run '^TestPythonClient$/^controller$/^submission-(retained|independent)$' ./acceptance
```

Require three passes each for `submission-retained` and
`submission-independent`. An empty selection or a skipped integration
test can exit successfully. Use the two subtest medians to exclude
wheel setup from the timing.

Measure the workspace tests separately. The selector covered 32 cases
at `ca1b748` and 40 at `ea19043`. Collect first to check the selection
at the revision under test. Keep the reports outside the checkout.

```sh
set -e
out=$(mktemp -d)
echo "$out"
selector='test_instance_refusal or test_invalid_submission_recovery or test_submission_failure or test_submission_interrupt'
uv run --directory examples/controller --locked pytest -q --collect-only -k "$selector"
for run in 1 2 3; do
  uv run --directory examples/controller --locked pytest -q -k "$selector" \
    --junitxml="$out/timing-$run.xml"
done
```

Check that every collected case passed in each run. Sum the `time`
attributes of the `testcase` elements in each report, including setup
and teardown. Take the median of the three sums and record the revision
and case count alongside it.
