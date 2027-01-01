# Prepare and run a reference workload

This example prepares a Python plugin and runs three supervised tools
([Q101](../../../docs/workload-reference.md)). A runs for
three seconds. Its child resists a graceful stop. B and its child must
both answer a fresh challenge after A drains. Only then does the plugin
start C and ask B to finish. The tools write diagnostics that resemble
results to exercise the distinction between logs and completion evidence.

Use an exclusive trusted workspace on a disposable host under
a delegated cgroup v2 service or an enclosing Windows job. Code and
the artifact publisher must be trusted. Keep the outer deadline and
cleanup owner even when running locally.

Build with `go build -o workload ./examples/workload/reference`.
The framework chooses a unique attempt identifier and supplies a digest
independently of the download.

```sh
./workload prepare --manifest "$url" --sha256 "$digest" \
  --workspace "$absolute_new_directory" --attempt="$id" --timeout 5m
```

A version 1 workload.yaml describes one target. Replace the example
sizes and digests with the exact lengths and lowercase SHA-256 hex of
the three artifacts. Serve them beside the manifest over HTTPS. Only
literal loopback addresses may use HTTP for tests.

```yaml
version: 1
target: linux/arm64
entry: plugin.py
dependency: sample_dependency
uv: {url: uv, bytes: 1, sha256: ...}
python: {url: python.zip, bytes: 1, sha256: ...}
project: {url: project.zip, bytes: 1, sha256: ...}
```

Use one plain filename per artifact, a top-level Python script and a
simple import name. The raw uv executable and relocatable Python ZIP
are platform specific. Use `bin/python3` on Linux and `python.exe` on
Windows at the archive root. The project ZIP contains `pyproject.toml`,
`uv.lock`, the script and local wheels including the `workload_sdk`
package and declared dependency. Use direct relative wheel sources.
Supply regular files and directories only. Expand links when publishing.
Keep the project independent of any parent workspace.

Each attempt gets one directory, even on failure. Exit zero and a
complete `ready.json` are both required. Expect a JSON object with
`version` 1, `attempt_id`, `manifest_sha256`, `interpreter` and `entry`.
Paths are slash-separated relative to the workspace. Use the interpreter
in `project/.venv` and the selected script in `project`. Preparation
imports the installed SDK and dependency in isolated mode and never
executes the script. Reconcile outer cleanup before using the workspace.

Reserve project/.venv for preparation. Reject prebuilt environments.
Use private home and cache paths and verify the installed interpreter
uses the staged Python base. On cancellation, stop and drain installers
before returning. Retain the outer owner for abrupt death.

## Publishing inputs

Use a 1–64 character attempt ID containing ASCII letters, digits,
underscores or hyphens. Use a clean absolute workspace path with an
existing parent, a positive timeout and a manifest URL without user
information, query or fragment. Redirects are refused. Limit the
manifest to 64 KiB and each input to 256 MiB. Each ZIP may have up to
20,000 entries and 512 MiB expanded. Count the project and the contents
of all its wheels together. Retain the Python executables'
execute bits on Linux. The workspace retains both ZIPs and the extracted
contents. Allow room for the environment and temporary installer files.

For the project, use Python 3.14 and a virtual root with direct local
wheels. Include only the script, the following kind of pyproject.toml,
its matching uv.lock and the wheels under `wheels/`. Generate the lock
on the publisher with `uv lock --offline --no-index` using the same uv
version. Keep dependency names identical to the source keys. Use
lowercase import names matching the distribution names with hyphens
replaced by underscores. The SDK and dependency must be distinct and
import from inside the prepared environment. Avoid build
backends, editable installs and workspace members.

```toml
[project]
name = "sample"
version = "1.0"
requires-python = ">=3.14"
dependencies = ["workload-sdk", "sample-dependency"]

[tool.uv.sources]
workload-sdk = { path = "wheels/workload_sdk-1.0-py3-none-any.whl" }
sample-dependency = { path = "wheels/sample_dependency-1.0-py3-none-any.whl" }
```

Do not depend on inherited Python or uv settings. The installer uses a
private home, the downloaded interpreter and local wheels. The timeout
covers transfers and installation. Allow a further five seconds for
child cleanup and leave the outer owner time to recover a stuck command.
An error, incomplete evidence or uncertain cleanup blocks use even if
files remain. The framework owns disposal after reconciliation.

## Build the sample on the publisher

Start outside the checkout with a new directory containing the target
executables as `uv` and `python.zip` described above. Use uv 0.14.0 and
Python 3.14.10 on the publisher. From the checkout root run the following
command, changing the target to `linux/amd64` or `windows/amd64` as needed.

```sh
python3 examples/workload/reference/build_sample.py "$artifacts" linux/arm64
```

The publisher builds [the SDK](workload_sdk.py) and [tools](sample_dependency.py)
as local wheels, generates a separate project lock outside the checkout
and adds [the plugin](plugin.py) to `project.zip`. It writes `workload.yaml`
and prints its digest. Publish the four files together. Pass that digest
to the framework through a trusted channel. For a local disposable test,
serve the directory on loopback and use its workload.yaml URL. Invoke
prepare as shown above. The origin can then go offline.

To run the opt-in test set `WORKLOAD_SAMPLE` to the absolute artifact
directory and `WORKLOAD_BINARY` to the absolute path of the target
binary. Run `go test -count=1 -run '^TestPreparedOperations$' ./examples/workload/reference`
under the outer owner. The test starts and stops its own loopback origin.
These variables belong to the test harness. For the separate two-project
preparation check set `WORKLOAD_FIXTURES` to the output of the
[fixture publisher](https://github.com/bhilton/remote-agent/blob/61efb7c41758fceebe1453db3fd0d0d83701733d/build_fixtures.py).
It takes a fresh directory and a relocatable Python root. Copy the target
uv executable into that directory as `uv`.

## Run a prepared plugin

Use the same binary, workspace, attempt ID and manifest digest after
successful preparation and outer cleanup. Run requires at least one millisecond
and optional plugin arguments after `--`. Each workspace permits one run.
Use an independent enclosing service or job to recover even if run dies.

```sh
./workload run --workspace "$absolute_new_directory" --attempt="$id" \
  --sha256 "$digest" --timeout 60s
```

Run checks the ready record against the supplied identifiers, exact
interpreter layout and entry script. It creates a fresh `operations`
directory and invokes the prepared Python in isolated mode with the
entry path followed by the absolute workload executable, the absolute
operations directory, the run budget in milliseconds and plugin arguments.
It starts no installer. The trusted plugin must fail on supervisor loss.
Run returns zero only on clean plugin success and verified tree drain.

The SDK invokes the following interface with absolute paths. Use a fresh
operation ID of 1–64 ASCII letters, digits, underscores or hyphens per
call. Choose IDs valid as distinct directory names on the target. Avoid
reserved Windows names and case-only differences. Bind a leading dash to
the option with `--id=-probe`. Limits are positive integer milliseconds
up to 24 hours.

```sh
./workload exec --results "$operations" --id A --mode duration \
  --limit-ms 3000 -- "$absolute_tool" "argument with spaces"
```

Exec exclusively creates `A` under the supplied directory. Only a zero
exec exit and one atomic `A/result.json` (at most 4096 bytes) together
establish completion. Version 1 uses exactly these JSON fields.

```json
{"version":1,"id":"A","mode":"duration","limit_ms":3000,"reason":"duration","exit_code":null,"forced":true,"cleanup":"confirmed"}
```

Modes are `timeout` and `duration`. Reasons are `exit`, the matching
mode on observed expiry with a live tool, or `uncertain` when exit races
expiry. Only a natural zero exit in timeout mode or observed expiry
in duration mode passes the sample. Unknown exit status is null. Never
attribute a forced exit code to the tool without evidence. Allow 250 ms
for Linux TERM, then force survivors. Windows targets the tool job
directly. Bound cleanup by five seconds. Failure to place, cancellation
of exec, wait failure or uncertain cleanup precludes a successful result.

Compare the monotonic observation of exit with the fixed deadline.
A delayed wait alone cannot prove a duration completed. Check liveness
using an original process handle at expiry. Publish only after verified
drain and release. The SDK checks the entire record including duplicate
keys, field types and matching request values. It bounds each wait by
the operation allowance and its remaining local budget. Go enforces the
run deadline independently, including plugin startup and stalls.

## Drive one remote attempt

Use Python 3.14 or later with the installed client. From
`examples/workload/`, import [the driver](../prepared.py). Supply the
origin, credentials, target version and boot mode from the assignment.
Build the executable for that target. The example below assumes Linux
ARM64 and the project published by `build_sample.py`.

```python
from pathlib import Path

from prepared import run_prepared
from remote_agent import Client

with Client(origin, ca=ca, cert=cert, key=key) as client:
    attempt = run_prepared(
        client=client,
        executor=Path("workload"),
        remote_root="/var/tmp/tests",
        target=("linux", "arm64"),
        expected_version=version,
        expected_boot_mode="normal",
        manifest_url=url,
        digest=digest,
    )
    for phase in (attempt.prepare, attempt.run):
        if phase is not None:
            print(phase.request_id, phase.process, phase.error, phase.deadline_expired)
            print(phase.evidence.verdict, phase.evidence.complete, phase.cleanup)
            print("Observed stop", phase.observed_stop)
    print(attempt.success, attempt.error)
```

Use an existing writable target directory. The driver creates a unique
subdirectory and uploads only the binary. It raises on setup failure.
After submission, keep the returned result, including partial files in
`phase.evidence.files`. A missing run means preparation or reinspection
blocked it. A successful operation verdict alone cannot pass the attempt.
A stop recorded in `phase.observed_stop` prevents a phase from passing
even when it first appeared on a cleanup read after a zero exit.

By default allow 30 seconds each for deployment and reinspection, 90
for prepare and 60 for run. Each outer command gets 10 additional seconds
for startup and executor cleanup. Allow another 10 each for reconciliation
and evidence per command. These budgets total 270 seconds. Remote timeouts still apply
if the controller dies. Local deadlines bound observation. A blocked
request can arrive later. Keep the origin assigned throughout, including
while outstanding writes are possible.

On lost submission replies the driver searches retained history once.
Never start a replacement on the strength of a missing match. Withdraw
the assignment on unknown cleanup or controller loss and let the
scheduler decide what to do next. The driver leaves the workspace for
diagnosis. Reclaim it only after resolving outstanding work.
