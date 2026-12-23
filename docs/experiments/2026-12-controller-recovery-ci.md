# Python submission recovery test cost in CI (Q99.3)

The [hosted run](https://github.com/bhilton/remote-agent/actions/runs/51403882645)
at `ca1b748` on 2026-12-23 UTC measured about 17 seconds of added test
execution across four parallel jobs. The two real HTTPS disconnect cases
accounted for most of the cost. Keep both cases in the existing controller
exercise. They verify different outcomes after the original command ran
and its reply was lost.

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

Use the [CI runner matrix](../../.github/workflows/ci.yml) and the locked
Python environment. From the repository root, run the HTTPS cases three
times and read the two subtest durations from each pass.

```sh
CGO_ENABLED=0 CONTROLLER_INTEGRATION=1 go test -v -count=3 \
  -run '^TestController$/^submission-(retained|independent)$' ./acceptance
```

Run the following command three times. After each invocation, verify
32 passes and sum the `time` attributes of the `testcase` elements in
the XML report. These include setup and teardown for each test. The
report path is relative to the controller directory.

```sh
uv run --directory examples/controller --locked pytest -q --junitxml=timing.xml \
  -k 'test_instance_refusal or test_invalid_submission_recovery or test_submission_failure or test_submission_interrupt'
```
