# Python client

Use `remote_agent` to inspect an assigned agent over HTTPS and check its
release before preparing a workspace. Submit tracked commands and observe
their outcomes, retrieve captured output, list processes, request stops
and remove finished records. Inspect files, check disk space and compute
checksums. Create directories, list entries, remove paths, upload files
and resume downloads. Stream archives and follow captured output and
application logs while commands run.

## Install

Use Python 3.14 or 3.15. For a published version, follow the
[release installation guide](../docs/installation.md#get-the-files).
Install the wheel on the controller and the matching agent binary on
the target. The client requires HTTPS with mutual TLS. The HTTP endpoint
started by `make run` is for [developer mode](../docs/configuration.md#developer-mode).

### Build a development wheel

From the repository root, build the wheel and install it into a separate
consumer environment. On Windows use
`consumer\Scripts\python.exe` in place of `consumer/bin/python`.

```sh
uv build --package remote-agent-client --wheel --out-dir dist
uv venv consumer
uv pip install --python consumer/bin/python dist/remote_agent_client-0.0.0.dev0-py3-none-any.whl
```

The wheel contains the client and type information. Deploy the agent
executable for each target separately.

## Inspect a target

Supply the issuing agent CA bundle, the controller's certificate chain
and its matching unencrypted private key as PEM files. As specified in
[ADR 0008](../docs/adr/0008-mutual-tls.md), the client verifies the
agent certificate against the supplied CAs without matching the hostname.
Any agent with a valid certificate from those CAs can answer. Confirm
the target assignment independently and keep it stable throughout the job.

```python
from pathlib import Path

from remote_agent import Client, VersionMismatchError

with Client(
    "https://192.0.2.10:8443",
    ca=Path("agent-ca.pem"),
    cert=Path("client.pem"),
    key=Path("client-key.pem"),
    connect_timeout=10,
    read_timeout=30,
) as agent:
    info = agent.inspect()
    print(info.os, info.arch, info.version, info.boot_mode)
    try:
        agent.require_version(info, "1.2.3")
    except VersionMismatchError as error:
        print(f"Expected {error.expected}, found {error.actual}")
        raise
```

Each inspection sends one `GET /v1/agent` without retries or redirects.
The default connect and read inactivity timeouts are 15 and 30 seconds.
Both must be positive and at most `threading.TIMEOUT_MAX` seconds.

`AgentInfo` is an immutable snapshot. Version, OS and architecture allow
identification even when older agents lack other fields. Missing
observations are `None`. A successful request can still report blocked
execution. Before new work, check the intended environment, a nonempty
`instance_id`, the expected containment mechanism and affirmative
`request_index_complete`, `process_containment_available` and
`process_cleanup_ready` values. Inspect again after any transition.

`require_version` compares strings exactly and makes no request. The
development version cannot distinguish builds. The framework supplies
its pin explicitly and decides how to handle a mismatch.

## Share a client within a worker

Create a synchronous `Client` inside each worker process. Never pass a
client, connection or pool between processes. While one thread waits or
reads a stream, another can call `inspect()` or `processes.stop()` on
the same client. Give each stream one reader. Use `with` blocks to close
streams before the client. Closing the client may leave a call blocked.

```mermaid
flowchart LR
    A[Worker A client] -->|start and observe| P[Tracked command]
    A -->|report process ID| C[Controller]
    C -->|recover by ID| B[Worker B client]
    B -->|get or stop| P
```

Before submission, save the request ID, inspected instance ID and exact
command inputs outside the worker so you can [recover a lost response](#recover-a-lost-response).
Report the process ID as soon as it arrives, before waiting or streaming.
For early handoff, omit `wait_seconds` on `start()`. Requests and process
snapshots contain read-only mappings that cannot be pickled. Pass plain
values such as `process.id` and `dict(process.labels)`.

Neither losing a worker nor closing a client stops a tracked command.
A sibling can continue its own work and use the saved ID on the same
assigned target to check the outcome or explicitly request a stop.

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

## Run a command

Run this inside the open client context after verifying the inspection
above. Keep the request until you know the process ID. Choose `argv` for a direct invocation or
`script` for shell text (Bash or Windows cmd.exe).

```python
from remote_agent import StartRequest, new_request_id

if not info.instance_id:
    raise RuntimeError("Cannot bind a command to this inspection")
request = StartRequest(
    request_id=new_request_id(),
    expected_instance_id=info.instance_id,
    script="echo ready",
    timeout_seconds=60,
)
process = agent.processes.start(request, wait_seconds=5, include_output=True)
while process.state != "finished":
    process = agent.processes.wait(process.id, include_output=True)
```

Check `process.outcome` and `process.exit_code` before treating the command
as successful. A nonzero exit, launch failure, timeout or interruption
is a process result. An interrupted command may lack a recorded reason.
A finished process can still have unconfirmed cleanup.

| Setting | Effect |
| --- | --- |
| Controller task deadline | Bound the whole task on the controller's clock, including retries and collection. |
| `StartRequest.timeout_seconds` | Agent deadline measured from command start. Omit for no deadline. |
| `start` and `get` with `wait_seconds` | Wait once for 0–3600 whole seconds. Omit for an immediate snapshot. |
| `wait(process_id, timeout_seconds=20)` | One bounded lookup. An unfinished process keeps running. |
| `Client.connect_timeout` and `Client.read_timeout` | Limit connection setup and read inactivity respectively. Allow room for the requested wait and network delays. |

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

### Recover a lost response

Each call makes one attempt. A failed submission response can mean the
command already ran. While the assigned target retains its record,
`agent.processes.start(request)` with the original frozen request can
recover the process even after an agent restart. Never refresh the
instance ID on replay. Wait and output options can change. After record
removal or expiry, replay on the same instance can launch the command
again. A later refusal cannot disprove earlier execution.

Once you know the process ID, use `agent.processes.get(process_id)`.
To preserve an outcome independently of output retrieval, wait without
output, record the outcome, then call `get(process_id, include_output=True)`.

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
