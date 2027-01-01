# Prepare a reference workload

Q101.1 exercises [preparation](../../../docs/workload-reference.md)
only. Use an exclusive trusted workspace on a disposable host under
a delegated cgroup v2 service or an enclosing Windows job. Code and
the artifact publisher must be trusted. Keep the outer deadline and
cleanup owner even when running locally.

Build with `go build -o workload ./examples/workload/reference`.
The framework chooses a unique attempt identifier and supplies a digest
independently of the download.

```sh
./workload prepare --manifest "$url" --sha256 "$digest" \
  --workspace "$absolute_new_directory" --attempt "$id" --timeout 5m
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

## Reproduce preparation

Use the [fixture publisher](https://github.com/bhilton/remote-agent/blob/a08f39d18d3c6cecb0eb1b83d8b9e68f258b6636/build_fixtures.py)
on a disposable build host with uv 0.14.0 and Python 3.14.10. It takes a
fresh fixture directory and the target's relocatable Python distribution
root. It writes python.zip and two project ZIPs containing synthetic SDK
and dependency wheels. Copy the target uv executable to `uv` in that
directory, including on Windows. Keep artifacts out of the checkout.

On a disposable target, set `WORKLOAD_FIXTURES` to the absolute fixture
directory and `WORKLOAD_BINARY` to the absolute path of the newly built
command. These variables belong to the test harness. Build the test
executable with `go test -c -o prepare.test ./examples/workload/reference`
for the target, then run it with `-test.v` in the outer service or job.
The harness serves both projects over loopback, supplies a fresh home
and empty search path, stops the server and checks each runtime from an
unrelated directory. Restrict the service to loopback to independently
exclude external access. Normal package tests skip this opt-in case.
