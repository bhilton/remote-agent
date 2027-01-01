# Run and check a workload

The Go executor writes and verifies 8 MiB of deterministic data. The
Python framework checks its exit, [events and artifact](../../docs/workload-events.md#example-format)
independently. Try it [locally](#run-locally) or [through an agent](#run-through-an-agent).

For a Python plugin with dynamically installed dependencies, see the
separate [workload preparation and supervision example](reference/README.md).

## Set up the controller

For the remote example, start with a checkout matching the published
agent and wheel (for example, tag `v0.1.39`).
On a Unix controller with Go and uv, open a fresh Bash shell at the
repository root. Keep this shell open and stop if setup fails. Choose
a temporary directory on an executable volume outside the checkout.
The examples use Python 3.14. Python 3.15 also works.

```bash
umask 077
work=$(mktemp -d) || exit 1
example="$PWD/examples/workload"
```

## Run locally

No agent, credentials or third-party Python packages are needed.
Build the executor for this machine.

```bash
go build -o "$work/executor" ./examples/workload/executor
uv run --no-project --python 3.14 python "$example/framework.py" \
  --executor "$work/executor" --workload "$example/workload.json" \
  --output-dir "$work/local"
```

Expect `local/events.jsonl`, `local/artifacts/data.bin` and this summary.

```json
{"exit_code": 0, "workload_verdict": "passed", "evidence_complete": true}
```

Try a separate attempt with a one-second operation timeout. The pauses
between writes alone exceed one second.

```bash
uv run --no-project --python 3.14 python - "$example/workload.json" "$work/timeout.json" <<'PY'
import json
import sys
from pathlib import Path
from uuid import uuid4

workload = json.loads(Path(sys.argv[1]).read_bytes())
workload.update(attempt_id=uuid4().hex, operation_timeout_seconds=1)
Path(sys.argv[2]).write_text(json.dumps(workload), encoding="utf-8")
PY
uv run --no-project --python 3.14 python "$example/framework.py" \
  --executor "$work/executor" --workload "$work/timeout.json" \
  --output-dir "$work/timeout"
```

Expect executor exit 1, verdict `failed` and complete evidence. The JSON
`exit_code` belongs to the executor. The local framework exits 0 for a
pass, 1 for a failed or indeterminate verdict and 2 for a preparation
error. Use a fresh directory and attempt ID for each new run.

## Run through an agent

First [set up the controller](#set-up-the-controller) to define `$work`
and `$example`. You can skip the local run.
The [published wheel](../../python/README.md#install) supplies `remote_agent`.
The checkout supplies `framework`, `remote`, the description and executor
source. Only the controller needs Python and client credentials.

1. [Deploy the agent](../../docs/operations.md) and verify the assignment,
   account, privileges and state volume. Keep the assignment stable.
   Choose a trusted writable workspace on the target.
2. Place the verified wheel in `$work` and the controller's `agent-ca.crt`,
   `client.crt` and `client.key` in a private `$work/credentials` directory.
3. Install the wheel into an external environment. Invoke its interpreter
   directly so the uv workspace cannot substitute the development client.
   Cross-build the executor for the **target**. This example uses Ubuntu
   ARM64 and release `0.1.39`. Substitute your release and target.

```bash
uv venv --python 3.14 "$work/venv"
python="$work/venv/bin/python"
uv pip install --python "$python" "$work/remote_agent_client-0.1.39-py3-none-any.whl"
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o "$work/executor-linux-arm64" ./examples/workload/executor
```

Save the following as `$work/attempt.py`. Adjust the address and expected
profile. For Linux x86-64 use `amd64`. For Windows build with `GOOS=windows`
and `GOARCH=amd64`, use an executable with the `.exe` suffix, the key
`("windows", "amd64")`, a path such as `r"C:\jobs"` and `job_object`.

```python
import json
import sys
from pathlib import Path
from uuid import uuid4

import remote_agent
from framework import Progress, WorkloadEvent
from remote import run_remote
from remote_agent import Client


def report(event: WorkloadEvent) -> None:
    if isinstance(event.payload, Progress):
        print(event.phase, event.payload.completed)


pin = "0.1.39"
if remote_agent.__version__ != pin:
    raise RuntimeError("Unexpected client version")

root = Path(__file__).parent
keys = root / "credentials"
attempt = uuid4().hex
description = json.loads(Path(sys.argv[1]).read_bytes())
description["attempt_id"] = attempt
workload = root / f"{attempt}.json"
workload.write_text(json.dumps(description), encoding="utf-8")
print("Attempt", attempt, flush=True)

with Client(
    "https://192.0.2.10:8443",
    ca=keys / "agent-ca.crt",
    cert=keys / "client.crt",
    key=keys / "client.key",
) as client:
    result = run_remote(
        client=client,
        workload=workload,
        executors={("linux", "arm64"): root / "executor-linux-arm64"},
        remote_root="/var/tmp/jobs",
        output_dir=root / attempt,
        expected_version=pin,
        expected_boot_mode="normal",
        expected_containment="cgroup",
        timeout_seconds=60,
        on_event=report if "--live" in sys.argv[2:] else None,
    )
    print("Request", result.request_id, "deadline expired", result.deadline_expired)
    process = result.process
    if process is not None:
        print("Process", process.id, process.state, process.outcome, process.exit_code)
        print("Initial cleanup", process.cleanup)
        print("Cleanup", result.cleanup)
        print("Observed stop", result.observed_stop)
    print("Errors", result.error, result.live_error)
    print("Callbacks", result.callbacks)
    print(result.workload_verdict, result.evidence_complete, result.success)
    if not result.success:
        raise SystemExit(1)
```

**Worker loss.** The printed attempt ID identifies the workload files.
`run_remote()` generates a separate request ID for the agent. If the
worker dies before returning it, you may be unable to tell whether the
command ran. Rerunning the script creates new work.
For [recovery after worker loss](../../docs/workload-events.md#remote-execution),
have the framework [save the request before submission](../../python/README.md#preserve-command-identity).

First collect after exit. Set `PYTHONPATH` for this invocation to load the
example modules from the checkout. The script creates a new description,
local evidence directory and remote attempt path for each invocation.

```bash
PYTHONPATH="$example" "$python" "$work/attempt.py" "$example/workload.json"
```

### Observe progress

After reconciling the first attempt, run a new one with a callback.

```bash
PYTHONPATH="$example" "$python" "$work/attempt.py" "$example/workload.json" --live
```

Look for increasing byte counts up to `8388608`. The phase tells you when
the reader completed the line. Only `live` indicates observation during
following. A `final` event arrived during final collection. Both can reach
the [callback](../../docs/workload-events.md#framework-callbacks) after
the command finishes. Keep callback work bounded.

## Interpret results

A normal remote pass ends with `passed True True`. The last value is
`result.success`, which the script checks before exiting. The remote
executor's exit code is in the process snapshot.

| Observation | Workload verdict | Evidence complete | Remote success |
| --- | --- | --- | --- |
| Normal zero exit with verified results and cleanup | Passed | Yes | Yes |
| Same natural exit with a stop recorded during cleanup | Passed | Yes | Yes |
| Stopped command that returned zero with passing evidence | Passed | Yes | No |
| Fully reported operation timeout | Failed | Yes | No |
| Missing terminal record without a conclusive failure | Indeterminate | No | No |
| Callback failed despite a verified pass | Passed | Yes | No |
| Passing workload with unconfirmed cgroup cleanup | Passed | Yes | No |

Check `result.observed_stop` for a stop request even after natural exit.
A pass evaluates completed work. A framework deciding whether to
start another command must also consider cancellation
([Q103](../../docs/adr/0055-workload-example.md#stops-during-cleanup-q103)).

## Troubleshoot an attempt

- **Preparation raised an exception.** Check the release, executor selection,
  target readiness and directory permissions. Setup can leave files behind.
  Never adopt a directory after a lost creation reply.
- **Submission outcome unknown.** Preserve the request ID and last snapshot
  if available. [Observe the original work](../../python/README.md#recover-a-lost-response)
  by request ID. The first submission can arrive after a lookup miss.
  [Account for outstanding starts](../../docs/operations.md#before-you-repair-or-retry)
  before reusing the resources. Rerunning the script submits new work.
- **Verdict passed but success is false.** Check `deadline_expired`, `error`,
  `live_error`, `callbacks`, the process outcome and `result.cleanup`.
  The framework preserves the first finished snapshot in `result.process`.
  If cgroup cleanup is still unconfirmed after bounded follow-up reads,
  look up the same process on the verified target before reusing it.
  Keep the original result even if cleanup later succeeds.

The caller manages retained files and process records. See the
[remote workflow](../../docs/workload-events.md#remote-execution) for
supervision and recovery limits. The separate [planned disconnect test](../../docs/workload-events.md#planned-disconnects)
keeps the device online.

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
