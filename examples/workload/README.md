# Run and check a local workload

This example pairs a standalone Go executor with a Python 3.14+ framework.
It runs without an agent, credentials or Python runtime dependencies.
The [event format](../../docs/workload-events.md#example-format) belongs
to this example.

From the repository root, with Go and uv available, build the executor
and run one attempt. The executable suffix works on Unix and Windows.
Choose a fresh output path under a trusted, existing directory.

```sh
go build -o executor.exe ./examples/workload/executor
uv run --locked --project examples/workload examples/workload/framework.py --executor ./executor.exe --workload examples/workload/workload.json --output-dir ./attempt-001
```

The executor writes 8 MiB of deterministic data to
`attempt-001/artifacts/data.bin`, verifies it and records progress and
outcomes in `attempt-001/events.jsonl`. The framework reads the events
after exit. It checks the operation order and compares the file with both
the expected bytes and the executor's measurement. A successful run prints

```json
{"exit_code": 0, "workload_verdict": "passed", "evidence_complete": true}
```

The framework exits 0 for a pass, 1 for a failed or indeterminate result
and 2 if it cannot start an attempt. The JSON `exit_code` belongs to the
executor. For a timeout example, copy the description, give it a new
attempt ID, set `operation_timeout_seconds` to 1 and run with the new file
and a fresh output path. The pauses between chunks alone exceed one
second. Expect executor exit 1, verdict `failed` and complete evidence.
A missing terminal event would leave that observed timeout conclusive
but its evidence incomplete.

## Checks

Run these from `examples/workload` with Go on PATH. The Python suite builds
and runs the executor so the two implementations exercise the same format.

```sh
go test ./executor
uv run --locked ruff format --check .
uv run --locked ruff check .
uv run --locked mypy .
uv run --locked pytest
```
