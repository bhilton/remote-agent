# Python client

Use the synchronous `remote_agent` client to run commands on an assigned
target over mutual TLS. Start with [one command](#run-a-command), then
[connect a test framework](#integrate-with-a-test-framework) or
[recover a lost response](#recover-a-lost-response).

## Install

On the controller, install the [verified wheel](../docs/operations.md#obtain-the-release-files)
into your framework's Python 3.14 or 3.15 environment. Use the same release
pin for the wheel and target binary. The examples use `0.1.7`. Substitute
your pin and interpreter path.

**Unix**

```sh
uv pip install --python .venv/bin/python ./remote_agent_client-0.1.7-py3-none-any.whl
```

**Windows**

```powershell
uv pip install --python .venv\Scripts\python.exe .\remote_agent_client-0.1.7-py3-none-any.whl
```

The wheel includes type information. [Deploy the target binary](../docs/operations.md)
separately. For a disposable trial on one machine, follow the
[installation guide](../docs/installation.md). The client requires HTTPS.
The developer endpoint started by `make run` uses HTTP.

## Inspect a target

Confirm the device assignment independently and keep it stable throughout
the job. The client [verifies the certificate chain](../docs/configuration.md#mutual-tls)
without checking the hostname. Another agent with the same issuer could
answer. Take expected values from the assignment and provisioning records,
including the remote platform, account, privileges and state directory.

Call `agent.inspect()` before preparing a workspace and again after any
transition. Each call sends one `GET /v1/agent` without retries or redirects.
The immutable `AgentInfo` snapshot can identify a release even if readiness
fields are missing (`None`). A successful inspection can report blocked
execution. [Check readiness](../docs/operations.md#verify-from-the-controller)
before starting work. It can change between requests.

## Run a command

Run this script with the interpreter above from the directory containing
your controller credentials. It assumes the [dedicated Ubuntu account](../docs/operations.md#dedicated-account)
on an ARM64 target. Replace the address, release pin and expected profile
for your deployment. For Windows, expect `windows`, `amd64` and `job_object`,
use the assigned Windows account and state path, and use `@echo ready`
to suppress command echo.

**Each run creates a new request.** If you lose a reply, use the
[recovery steps](#recover-a-lost-response) before running anything else.

```python
from pathlib import Path

import remote_agent
from remote_agent import CapturedOutput, Client, StartRequest, new_request_id

pin = "0.1.7"
if remote_agent.__version__ != pin:
    raise RuntimeError(f"Expected client {pin}, found {remote_agent.__version__}")

with Client(
    "https://192.0.2.10:8443",
    ca=Path("agent-ca.crt"),
    cert=Path("client.crt"),
    key=Path("client.key"),
) as agent:
    info = agent.inspect()
    print(info)
    agent.require_version(info, pin)
    if (
        info.os != "linux"
        or info.arch != "arm64"
        or info.boot_mode != "normal"
        or info.user != "remote-agent"
        or info.elevated is not False
        or info.state_dir != "/var/lib/remote-agent"
        or info.developer_mode is not False
        or info.process_containment != "cgroup"
    ):
        raise RuntimeError("Unexpected target profile")
    if (
        not info.instance_id
        or info.request_index_complete is not True
        or info.process_containment_available is not True
        or info.process_cleanup_ready is not True
    ):
        raise RuntimeError("Agent is not ready for new work")

    request = StartRequest(
        request_id=new_request_id(),
        expected_instance_id=info.instance_id,
        script="echo ready",
        timeout_seconds=15,
    )
    print("Submitting", request.request_id, request.expected_instance_id, flush=True)
    process = agent.processes.start(request)
    print("Process", process.id, flush=True)
    process = agent.processes.wait(process.id, timeout_seconds=20)
    if process.state != "finished":
        raise RuntimeError(f"Still {process.state}. Check process {process.id}")

    print(process.outcome, process.exit_code, process.cleanup, flush=True)
    result = agent.processes.get(process.id, include_output=True)
    for name, stream in (("stdout", result.stdout), ("stderr", result.stderr)):
        if isinstance(stream, CapturedOutput):
            print(name, stream.data, "more", stream.more)
        else:
            print(name, stream)
    if process.outcome != "exited" or process.exit_code != 0:
        raise RuntimeError(f"Command failed. Check process {process.id}")
```

Expect `exited`, exit code `0`, stdout containing `ready` and empty stderr.
Windows normally uses CRLF line endings. If the wait returns with
unfinished work, use `agent.processes.get(process.id)` or wait again within
your budget. The command can continue after the script exits.

`require_version` compares strings exactly without another request. A
`VersionMismatchError` exposes `expected` and `actual`. The framework decides
when to check. On mismatch, withhold new work and keep inspection, process
lookup, stop requests and evidence reads available for
[diagnosis](../docs/adr/0054-python-client.md#version-checks-and-recovery).
The shared development version cannot distinguish builds.

## Understand the result

Use `script` for Bash or Windows cmd.exe text, or `argv` for a direct
invocation. Supply exactly one. A nonzero exit, launch failure, timeout
or interruption is a process result. An interrupted command may lack a
recorded reason. Record the outcome before fetching output so a collection
failure cannot hide it.

Check [cleanup](../docs/operations.md#unconfirmed-cleanup) separately.
Linux cgroup cleanup can still be `unconfirmed` at completion. Read the
process again to check progress. A released helper may remain alive.
Other containment mechanisms can omit this field.

By default both streams are captured separately. Check `process.stdout`
and `process.stderr` independently, even when the command succeeded.

| Value | Meaning |
| --- | --- |
| `CapturedOutput` | Valid size and optional inline bytes. With `include_output=True`, `data` holds up to the first 65,536 bytes and `more` indicates a longer snapshot. Otherwise both fields are `None`. |
| `InvalidOutput` | Missing or malformed capture information. Log `reason` and retain `size` when available as a minimum for later collection. |
| `None` | No separate capture. For example, `Capture(stderr="stdout")` sends both streams to stdout. |

An empty prefix is `b""`. More bytes may arrive after a snapshot.
An invalid stream leaves the process outcome and the other stream
available. The client makes no extra requests to recover it.

## Integrate with a test framework

### Share a client within a worker

Create a synchronous `Client` inside each worker process. Never pass a
client, connection or pool between processes. While one thread waits or
reads a stream, another can call `inspect()` or `processes.stop()` on
the same client. Give each stream one reader. Use `with` blocks to close
streams before the client. Closing the client may leave a call blocked.

### Preserve command identity

The script prints identifiers for a human. To survive worker loss, have
the parent retain the submission details **before** it allows the worker
to call `start()`.

```mermaid
sequenceDiagram
    participant P as Framework parent
    participant W as Worker
    participant A as Agent
    W->>A: Inspect assigned target
    A-->>W: Instance and readiness
    W->>P: Original request ID, instance and inputs
    P->>P: Save intent with the assignment
    P-->>W: Authorize submission
    W->>A: Start once
    A-->>W: Process ID
    W->>P: Report ID before waiting
    W->>A: Wait without output
    A-->>W: Finished process
    W->>P: Record outcome before collecting evidence
```

Keep the assignment, release pin and exact `StartRequest` arguments,
including the original `expected_instance_id` and `request_id`. Protect
sensitive scripts and environment values. Pass plain values between
processes. Requests and process snapshots can contain read-only mappings
that cannot be pickled. Reconstruct a request from its public inputs.

Omit `wait_seconds` on submission so the worker can report `process.id`
immediately. Save the ID outside the worker before waiting or streaming.
Retain the outcome, exit code and cleanup status even if evidence collection
fails. Track how much output the controller actually saved.

### Manage deadlines and parallel tasks

| Limit | Effect |
| --- | --- |
| Framework deadline | The whole task on the parent's clock, including recovery and collection. |
| `StartRequest.timeout_seconds` | The runner requests termination when this interval from command start elapses. Omit for no agent deadline. |
| `wait(process_id, timeout_seconds=20)` | One observation. An unfinished process keeps running. |
| `start` or `get` with `wait_seconds` | A single wait of 0–3600 whole seconds. Omit for an immediate snapshot. |
| `Client` parameters `connect_timeout` and `read_timeout` | Connection setup and read inactivity. Defaults are 15 and 30 seconds respectively. |

Both client timeouts must be positive and at most `threading.TIMEOUT_MAX`
seconds. Allow room for waits and network delays. A deadline check between
calls cannot interrupt a blocked worker. Enforce the task deadline from
the parent. Killing a worker or closing its client does not stop remote
work. Even after the agent deadline, a command can continue through its
[grace period](../docs/adr/0014-stopping-a-process.md). Check the outcome
and cleanup separately.

Parallel workers can use separate clients on one target. The framework
coordinates workspace access and device-wide actions. Every authenticated
client can manage every command, regardless of labels.

### Recover a lost response

Each call makes one attempt. A missing or unusable start reply leaves
execution uncertain. A [refusal before admission](../docs/operations.md#find-a-problem-by-symptom)
such as 409 `agent_instance_changed` means this attempt launched nothing.
It cannot settle an earlier lost reply.

Recheck the assignment and environment before acting. **If permission to
run has expired, observe without calling `start()`.** The worker may have
died before sending anything, so even an identical replay could start
the command for the first time.

| What the parent knows | How to observe the original work |
| --- | --- |
| Process ID | Call `agent.processes.get(process_id)` and compare `process.request_id` with the saved request ID before acting. |
| Request ID only | Call `agent.processes.list()` without filters. Follow every [page](#manage-tracked-processes) with `after=page.next` until `next` is `None`, even across empty pages. Look for a unique match. |
| No reliable match | Keep the outcome unknown. A lookup miss or a later refusal cannot rule out execution. [Reconcile the effects](../docs/operations.md#before-you-repair-or-retry) before authorizing new work. |

A listing cannot verify the submitted body. If execution is still authorized
and you can rely on retention, `agent.processes.start(request)` with the
unchanged request can recover a retained process even after an agent
restart. Never refresh the instance ID on replay. Wait and output options
can change. Removal, expiry or lost state can allow the same request to
execute again on the original instance. Keep records until recovery ends.

### Recover after worker termination

Open a new client in a surviving or replacement worker and use the
parent's records to [observe the command](#recover-a-lost-response).
If termination is required, [request a stop](#manage-tracked-processes)
and check the outcome. The stop response alone cannot confirm termination.

If recovery requires a reboot, pause new submissions, coordinate sibling
tasks and collect available evidence first. Verify the assignment, new
boot, environment, release and readiness before resuming. A reconnect or
a changed agent instance alone cannot establish a reboot. If the previous
work cannot be accounted for, [keep the target out of the pool](../docs/recovery.md#decide-what-can-run).

## Inspect files and available space

Inside the open client context, pass absolute paths as strings in the
target's syntax. The agent cleans paths and follows symbolic links.
A controller on Linux can pass a Windows path such as `r"C:\work\input.bin"`.

```python
space = agent.files.space("/var/tmp/work")
print(space.available_bytes, space.total_bytes)

item = agent.files.stat("/var/tmp/work/input.bin")
if item.type == "file":
    digest = agent.files.checksum(item.path, read_timeout=300)
    print(digest.path, digest.size, digest.sha256)
```

Each call returns a fresh immutable snapshot. `FilesystemSpace` reports
what the agent account can use. Zero available bytes is valid and a
check reserves no space. `FileInfo.modified_at` preserves the UTC timestamp
as text, including fractional seconds. `mode` is a four-digit octal string
when reported and `None` on Windows.

The agent reads the entire file for `checksum()` without sending progress.
Set `read_timeout` in seconds to allow a longer wait for this request
alone. Omit it or pass `None` to use the client default. The connection
timeout and concurrent requests are unaffected. Use `FileChecksum.size`
with its SHA-256 digest because the file can change after `stat()`.
A missing path raises `AgentError` with code `file_not_found`.

## Upload a file

Pass bytes for small inputs. The target creates missing directories only
when you request it.

```python
result = agent.files.write("/work/config.json", b'{"runs": 3}', create_parents=True)
print(result.info.path, result.created, result.sha256)
```

For larger files, open the local source in binary mode. Supply the number
of bytes to read from its current position. The client leaves it open.

```python
import os
from pathlib import Path

with Path("test-program").open("rb") as source:
    result = agent.files.write(
        "/work/test-program", source, size=os.fstat(source.fileno()).st_size, mode=0o755
    )
```

On Unix, omitting `mode` preserves existing permissions and gives a
new file mode `0o644`. Windows ignores this option. Each call sends one full file
and checks the returned size and SHA-256 against the bytes sent. Keep
the source stable. When deploying a pinned release, also check the
digest against your trusted release manifest before using the binary.

`UploadSourceError` indicates a local read failure or an invalid or
short source. An inconsistent success response raises `ProtocolError`.
A lost reply can follow a successful replacement. Only retry if you
control the destination and can supply identical content and options
from the beginning. A retry may report replacement even if the first
request created the file.

## Resume a file download

Use `agent.files.read(path, offset=0)` inside an open client context.
It returns a `ReadStream`, the same single-reader iterator as captured
stdout and stderr. Each call opens one HTTPS response and yields raw
bytes in chunks of at most 64 KiB. Use a `with` block to release the
connection even if you stop reading early.

For a stable remote file, keep its expected size and identity with the
partial download. In this example the caller owns the local file and
has already verified that any saved prefix belongs to this source.

```python
from pathlib import Path

from remote_agent import Client


def resume(agent: Client, source: str, partial: Path, expected_size: int) -> None:
    with partial.open("ab") as destination:
        saved = destination.tell()
        with agent.files.read(source, offset=saved) as stream:
            if stream.end_offset != expected_size:
                raise ValueError("Remote file size changed")
            for chunk in stream:
                destination.write(chunk)
```

`end_offset` is the absolute byte position after the last byte in the
response. It is available before iteration and remains available after
an error. Starting at EOF succeeds with no chunks. Starting beyond EOF
raises `AgentError` with HTTP 416 and code `offset_out_of_range`.

After a disconnect, reopen the partial file and resume from its actual
length. A destination may have saved only part of the last chunk. The
client leaves retries and publication of the completed file to you.

The agent bounds the response at the size observed on open. Appends do
not extend it. A rewrite can still change unread bytes, and a retry can
open a replacement of the same size. Keep the source stable throughout
collection. For stronger verification, compare the SHA-256 of the entire
local file, including the saved prefix, with `agent.files.checksum(source)`
before publishing it.

## Collect a directory archive

After the workload stops writing, collect a directory in one request.
The agent streams an uncompressed tar. Save it to a temporary file so
an interruption leaves any previous collection intact.

```python
from pathlib import Path
from tempfile import TemporaryDirectory

destination = Path("results.tar")
with TemporaryDirectory(dir=destination.parent) as staging:
    pending = Path(staging) / destination.name
    with (
        pending.open("wb") as tmp,
        agent.files.archive(
            "/results", include=["logs/**", "**/*.json"], exclude=["logs/debug/**"]
        ) as archive,
    ):
        for chunk in archive:
            tmp.write(chunk)
    pending.replace(destination)
```

Patterns match case-sensitive relative names with forward slashes on
every target. `logs/**` includes descendants and `**/*.json` also
matches top-level files. Exclusions prune matching directories.
**An empty include sequence selects everything** before exclusions.
Check dynamically built filters before calling. No matches produce a
valid empty archive. Verify required members before relying on the result.

`ArchiveStream` yields at most 64 KiB per chunk. Iterate to the end even
if a tar parser has already stopped, because the HTTP transfer can still
fail. Closing early discards the rest. After interruption, start over
with a new call. For a large file that needs resume, use `files.read`.

## Prepare a workspace and collect evidence

Use `exclusive=True` when a job needs a fresh directory. The agent creates
missing parents and refuses any existing entry at the final path with
`409 already_exists`. For a reusable directory, omit the option. Existing
contents survive and `DirectoryResult.created` is false.

```python
workspace = agent.files.mkdir("/var/tmp/jobs/run-42", exclusive=True)
results = agent.files.mkdir(workspace.info.path + "/results")
```

Creation does not lock the directory. If the reply is lost, a conflict
on a later attempt cannot tell you who created it. Keep ownership and
retry decisions in the framework.

After the command finishes, list the immediate entries or pass
`recursive=True` to descend into subdirectories.

```python
listing = agent.files.list(results.info.path, recursive=True)
for entry in listing.entries:
    if entry.error is not None:
        print("Could not read", entry.path, entry.error)
    elif entry.type == "file":
        print(entry.path, entry.size)

if not listing.complete:
    print("Some evidence may be missing")
```

The agent follows a link at the requested root but reports child symbolic
links as links. A nested directory read failure leaves other entries
available. `complete` means no entry reported an error. Files can still
change during traversal. Failure to open the root raises `AgentError`.
A broken response yields no listing. The client validates the entire
document before returning it and raises `ProtocolError` above 16 MiB of
decoded JSON. List smaller subdirectories separately for larger trees.

### Remove a path

`agent.files.remove(path)` removes a file, a link itself or an empty
directory. A nonempty directory raises `409 directory_not_empty`.
Use `recursive=True` only when the whole tree is disposable and the
framework has exclusive access. A failed removal may leave part of the
tree. After a lost response, establish that removal has finished before
reusing the path.

`missing_ok=True` suppresses only `404 file_not_found`. On Windows this
can also mean an intermediate component is a file. The client does not
retry any of these operations.

## Retrieve captured output

Use `agent.processes.stdout(process_id, offset=0)` or `stderr` for a
finite snapshot. Opening the stream makes one request. Read it inside
a `with` block so an early exit closes the response. Each chunk contains
raw bytes. A running process can write more after the snapshot.

For a finished process, save the outcome first. This example saves
stdout to a new file, starting with any inline prefix already received.

```python
from remote_agent import InvalidOutput

if isinstance(process.stdout, InvalidOutput):
    raise RuntimeError(process.stdout.reason)
if process.stdout is None:
    raise RuntimeError("stdout was not captured separately")
expected_end = process.stdout.size
with Path("stdout.bin").open("xb") as destination:
    prefix = process.stdout.data or b""
    destination.write(prefix)
    saved = destination.tell()
    with agent.processes.stdout(process.id, offset=saved) as output:
        if output.end_offset < expected_end:
            raise RuntimeError("Captured output shrank")
        expected_end = output.end_offset
        for chunk in output:
            destination.write(chunk)
```

Keep `expected_end` separately from the number of bytes saved. A child
can append output after the command exits. Even if the transfer breaks,
the larger end advertised in its headers matters. On a transport failure,
verify the target and process, reopen the partial file for append and
resume from its actual retained length. Apply the same end check on
each attempt. Retry policy and storage errors belong to the caller.

An offset at the end returns an empty stream. An offset past it raises
`AgentError` (416). A discarded stream or stderr merged into stdout
has no separate capture (404). Invalid framing raises `ProtocolError`
before iteration. A disconnect during a valid response raises
`TransportError` and leaves previously delivered chunks available to save.
Closing the stream leaves the command running.

## Follow live output

Open `follow_stdout()` or `follow_stderr()` with a process ID. Opening
waits for the agent to accept the request, even if the command is quiet.
Use one reader and keep the client and stream open for the entire loop.

```python
from pathlib import Path

from remote_agent import OutputData, OutputHeartbeat

with Path("stdout.bin").open("ab") as destination:
    saved = destination.tell()
    with agent.processes.follow_stdout(process.id, offset=saved) as output:
        for event in output:
            match event:
                case OutputData(offset, data):
                    if destination.write(data) != len(data):
                        raise OSError("short output write")
                    saved = offset + len(data)
                case OutputHeartbeat():
                    continue
```

Use a destination reserved for this process and stream. After a
disconnect, verify the target and process and resume from the bytes
actually retained. Reconcile the destination after a short write.
If the checkpoint must survive a crash, make the bytes durable before
saving their position. Each call makes one attempt.

A heartbeat shows that the stream is responsive. The command itself
may be stuck. The default quiet interval is 5 seconds. Set
`heartbeat_seconds` to a whole number from 1 to 300. The client read
timeout or the call's `read_timeout` override must exceed this interval.
Allow extra time for scheduling, especially on simulated targets.

Another thread can call `output.cancel()` to interrupt observation.
The pending or next read raises `StreamCancelledError` once if
cancellation wins. Let the reader exit the context for cleanup.
An opening request or a blocked destination write cannot be interrupted
this way. If cancellation was requested during open, check the worker's
stop flag immediately after opening. Neither cancelling nor closing a
stream stops the command. Observe its outcome separately with `wait()`.

## Collect application logs

Pass a sequence of 1 to 64 absolute target paths or wildcard patterns.
Include rotated names in a pattern when they matter. A file that appears
and disappears between observations can go unseen. Resume checks up to
the last 256 delivered bytes, so earlier edits alone can go undetected.

```python
paths = ["/var/log/app.log*"]
before = agent.logs.baseline(paths)
if not any(file.path == "/var/log/app.log" for file in before.files):
    raise RuntimeError("required log missing")

# Run the workload, then save each batch and cursor together.
with agent.logs.collect(paths, cursor=before.cursor) as logs:
    for batch in logs:
        save_batch(batch.events, batch.cursor)
```

Here `save_batch` is your controller's durable write. A baseline records
each file's end individually and skips history. Check required files
before starting work because an unreadable wildcard directory can look
empty. A reported problem raises `IncompleteBaselineError` with all
`LogError` observations in `errors` and no usable cursor.

Omit `cursor` to collect from the beginning. Keep even empty batches,
which can advance the cursor. Resume explicitly with the last saved
opaque cursor on the same target and paths. A refused cursor raises
`AgentError`. Only normal exhaustion confirms completion. Interruption
discards the unfinished batch. A busy writer can prevent exhaustion.
Both calls accept `read_timeout` in seconds for inactivity and default
to the client's timeout. Set your own overall deadline and use
`logs.cancel()` from another thread after opening, as for live output.

Within a response, track `LogFound` and `LogRenamed` by file number.
`LogData` carries raw bytes, offset and the last announced path. Two
files may share a name during rotation. `LogRotated` and `LogRemoved`
give final offsets. Review `LogLost`, `LogTruncated` and `LogError` for
gaps. After a numbered error, reading may resume or the file may be
retired silently.

The decoder limits each group to 65,536 frames, 16 MiB of JSON headers
(4 MiB per line) and strictly less than 1 MiB plus 64 KiB of payload
(64 KiB per frame). These limits include skipped frames and apply across
the entire baseline. Each response allows 65,536 distinct file numbers
and 16 MiB of retained UTF-8 paths including unresolved read failures.
The agent follows at most 256 files simultaneously. Exceeding a decoder
limit raises `ProtocolError`.

### Follow application logs continuously

Use one reader for the stream. Opening confirms that the agent accepted
the request. Its first scan may still be pending. Files that appear later
can join the stream.

```python
from remote_agent import StreamCancelledError

with agent.logs.follow(paths, cursor=before.cursor, heartbeat_seconds=5) as logs:
    try:
        for batch in logs:
            save_batch(batch.events, batch.cursor)
    except StreamCancelledError:
        pass
```

The default heartbeat interval is 5 seconds. Choose 1 to 300 whole
seconds and allow more time in the client or per-call `read_timeout`.
An empty batch can repeat a quiet cursor or carry a changed position.
Save raw bytes or checkpoint partial records with each cursor. A batch
can split a UTF-8 character.

Even a clean HTTP end raises `ProtocolError`. A broken connection or
timeout raises a `TransientTransportError` subclass. Completed batches
remain valid. To resume, call `follow` again with the same paths and the
last saved cursor. File numbers start fresh in each response.

Command completion leaves the stream open. Have the controlling thread
call `logs.cancel()`. If the reader saves evidence, let it finish saving
the current batch and join it. Then call `collect` from the last saved
cursor under a separate overall deadline. The [example controller](../examples/controller/README.md#live-output-and-logs)
uses a single writer that ignores late messages, so it can start the
drain even if the reader is blocked opening a request. A short-lived
file seen only in a discarded batch may be gone by the next read.

## Manage tracked processes

Use the process ID saved at submission whenever possible. Another worker
can open its own client for the same assigned target and use that ID.
To find records by label, request one page at a time. The default limit
is 100 and the allowed range is 1–1,000. Every label must match.

```python
job_id = "job-42"
after: str | None = None
while True:
    page = agent.processes.list(state="running", labels={"job": job_id}, after=after)
    for item in page.processes:
        print(item.id, item.request_id)
    after = page.next
    if after is None:
        break
```

Keep the same filters across pages. A filtered page can be empty and
still have a continuation. Records can change during the scan. Labels
do not establish ownership, and a missing match cannot disprove execution.

Call `agent.processes.stop(process_id)` to request termination. This
returns a snapshot without waiting for termination. Repeating a stop
leaves the first request and original grace period in effect. A natural
exit can race the stop. Use `wait()` within the controller's deadline
to learn the outcome.

After collecting evidence and resolving outstanding retries, call
`agent.processes.remove(process_id)`. Success returns `None`, deletes
captured output and frees the request ID for reuse. Removal never stops
a running command. Missing records raise `AgentError` (404), including
on a second removal. A 409 can indicate unfinished work, an unresolved
record or unconfirmed cleanup. Check the error's `code`.

## Errors

Catch `RemoteAgentError` for all client failures or handle specific
subclasses. Keep inspection failures separate from a version mismatch.

| Exception | Meaning |
| --- | --- |
| `ConfigurationError` | Invalid local settings, arguments or credentials, or use after close |
| `TLSError` | TLS handshake or certificate verification failed |
| `TransportError` | Communication failed |
| `TransientTransportError` | A communication failure that may clear, including `AgentConnectionError` and `AgentTimeoutError` |
| `IncompleteBaselineError` | The agent reported problems recording log positions |
| `StreamCancelledError` | A caller cancelled the stream |
| `UploadSourceError` | The local reader failed to provide the requested bytes |
| `ProtocolError` | The reply could not be interpreted safely |
| `AgentError` | The agent returned an HTTP error with `status`, `code` and `message` |
| `VersionMismatchError` | The supplied snapshot differs from the expected release |

Catch `TransientTransportError` before its parent `TransportError`.
Examples include connection refusal, temporary DNS failure, an unexpected
disconnect and a timeout. Certificate failures, recognized protocol
violations and HTTP error statuses are outside this category. The HTTP
reader can report some malformed chunk headers as a disconnect, so the
exception alone cannot establish that replay is safe. A permanent DNS failure or a
connection failure with no recognized cause raises the broader
`TransportError`. An interrupted error body raises
`ProtocolError` with the HTTP status in the diagnostic.

A transient failure can occur after a command starts. The client never
retries automatically. Check the operation and your recovery budget
before retrying. For an uncertain submission, keep the original request
and instance ID. Once you have the process ID, use it for lookup.

## Development

### Build a development wheel

From the repository root, build the wheel and install it into a separate
consumer environment. On Windows use
`consumer\Scripts\python.exe` in place of `consumer/bin/python`.

```sh
uv build --package remote-agent-client --wheel --out-dir dist
uv venv consumer
uv pip install --python consumer/bin/python dist/remote_agent_client-0.0.0.dev0-py3-none-any.whl
```

### Run checks

The package and both examples share the repository's `uv.lock`. Run these
checks from `python/` with `UV_PYTHON` set to the desired minor version.

```sh
uv run --locked ruff format --check .
uv run --locked ruff check .
uv run --locked mypy .
uv run --locked pytest
```

From the repository root, run both acceptance checks.

```sh
go test -run '^TestPythonOperationCoverage$' ./acceptance
PYTHON_CLIENT_INTEGRATION=1 go test -count=1 -run '^TestPythonClient$' ./acceptance
```

[`TestPythonOperationCoverage`](../acceptance/python_client_test.go)
compares the declared mapping of public calls and [consumer](tests/consumer.py)
scenarios with the OpenAPI operation IDs. To verify behavior,
`TestPythonClient` installs the wheel outside the checkout, type-checks
the consumer and runs the consumer and both examples against real agents
with that wheel. Use `-count=1` because Go's test cache misses Python changes.
