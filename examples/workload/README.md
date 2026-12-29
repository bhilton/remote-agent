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

## Run through an agent

Use the [installed client wheel](../../python/README.md#install) on the
controller. Assign a stable target independently because the agent CA can
authenticate more than one machine. Choose trusted directories on both
ends. Build for the assigned OS and architecture, for example from the
repository root in a Unix shell.

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o executor-linux-amd64 ./examples/workload/executor
```

Run this Python in `examples/workload` with the wheel installed. Supply
your endpoint, certificate paths, exact deployed version and expected
environment. On Windows use an absolute drive path such as `r"C:\jobs"`,
a native executable keyed by `("windows", "amd64")` and `job_object`.

```python
from pathlib import Path

from framework import Progress, WorkloadEvent
from remote import run_remote
from remote_agent import Client


def report(event: WorkloadEvent) -> None:
    if isinstance(event.payload, Progress):
        print(event.phase, event.payload.completed)


with Client(
    "https://192.0.2.10:8443",
    ca=Path("agent-ca.pem"),
    cert=Path("client.pem"),
    key=Path("client-key.pem"),
) as client:
    result = run_remote(
        client=client,
        workload=Path("workload.json"),
        executors={("linux", "amd64"): Path("../../executor-linux-amd64")},
        remote_root="/var/tmp/jobs",
        output_dir=Path("evidence-001"),
        expected_version="1.2.3",
        expected_boot_mode="normal",
        expected_containment="cgroup",
        timeout_seconds=60,
        on_event=report,
    )
    print(result.request_id, result.process, result.deadline_expired, result.error)
    print(result.live_error, result.callbacks)
    print(result.workload_verdict, result.evidence_complete, result.success)
```

Choose a fresh attempt ID and local directory for every run. Preparation
errors propagate and can leave directories behind. Never adopt a directory
after a lost creation reply. Only the executor creates the remote
`output` child under the attempt ID.

Omit `on_event` to collect only after exit. With a callback the controller
allows up to `evidence_seconds` to open the follow before submission.
One worker delivers validated events in order, including records completed
during final collection. A live event can be stale when delivered.
Bound callback work because the controller waits for it after collecting
evidence. A live observation error or callback failure prevents success
even if the workload passes. See [framework callbacks](../../docs/workload-events.md#framework-callbacks).

The controller starts its clock before submission and requests a stop
on expiry if it learns the process ID. It allows `reconciliation_seconds`
(default 10) to resolve outstanding work after expiry. A lost reply can
leave a command running. Keep the request ID and last snapshot for
recovery and avoid resubmission. After confirmed completion the framework
collects events and the artifact with a separate `evidence_seconds` budget
(default 30). Check `success` because even a stopped process can exit zero.
The caller manages retained files and process records. See the
[remote workflow](../../docs/workload-events.md#remote-execution).

The [installed example](installed.py) simulates a
[planned disconnect](../../docs/workload-events.md#planned-disconnects).
The [parent](disconnect.py) reserves one device before a live callback
publishes the acknowledgment. The allowance expires even if the write
blocks or the worker disappears. Only verified recovery releases the
device. The helper stays online and no power operation runs.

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
