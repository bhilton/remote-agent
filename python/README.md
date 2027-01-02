# Python client

Use the synchronous `remote_agent` client to run commands on an assigned
target over mutual TLS. Start with [one command](#run-a-command), then
[connect a test framework](#integrate-with-a-test-framework),
[recover a lost response](#recover-a-lost-response) or
[choose an evidence collection method](#choose-an-evidence-collection-method).

## Install

On the controller, install the [verified wheel](../docs/operations.md#obtain-the-release-files)
into your framework's Python 3.14 or 3.15 environment. Use the same release
pin for the wheel and target binary. Run these commands from the directory
containing the wheel. Substitute your version for `0.1.39` throughout
and point `--python` at your existing framework interpreter. The examples
assume a virtual environment named `.venv` in this directory.

**Unix**

```sh
uv pip install --python .venv/bin/python ./remote_agent_client-0.1.39-py3-none-any.whl
```

**Windows**

```powershell
uv pip install --python .venv\Scripts\python.exe .\remote_agent_client-0.1.39-py3-none-any.whl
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
for your deployment. For a root service, adjust the user and elevation
checks. For persistent state, also use the assigned boot mode and its
separate state directory. For Windows, expect `windows`, `amd64` and `job_object`,
use the assigned Windows account and state path, and use `@echo ready`
to suppress command echo.

**Each run creates a new request.** If you lose a reply, use the
[recovery steps](#recover-a-lost-response) before running anything else.

```python
from pathlib import Path

import remote_agent
from remote_agent import CapturedOutput, Client, StartRequest, new_request_id

pin = "0.1.39"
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

The script checks the installed wheel before connecting. After inspection,
`require_version` checks for an exact match against the pin without another
request. A `VersionMismatchError` exposes `expected` and `actual`. The framework decides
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

For Windows scripts, set `cwd` to an absolute drive-letter path such as
`r"C:\tests"` or inherit one from the agent. UNC and device paths can make
`cmd.exe` switch to the Windows directory. The runner reports
`start_failed` before launching the shell in these cases. Direct `argv`
commands follow the selected program's rules.

A late stop can leave `process.outcome == "exited"` and the command's
own exit code intact even with `process.stop.forced` true. That flag
reports recorded runner escalation. `process.leftover_children_stopped`
estimates how many tracked processes remained before ordinary-exit
cleanup. Neither proves termination ([reporting errata](../docs/api.md#3-wait-by-process-id)).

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

Use the [framework integration guide](../docs/framework-integration.md)
to choose command boundaries and plan for worker loss and cleanup.

### Share a client within a worker

Create a synchronous `Client` inside each worker process. Never pass a
client, connection or pool between processes. While one thread waits or
reads a stream, another can call `inspect()` or `processes.stop()` on
the same client. Give each stream one reader. Use `with` blocks to close
streams before the client. Closing the client may leave a call blocked.

### Preserve command identity

The script prints identifiers for a human. To survive worker loss, have
the parent retain the submission details **before** it allows the worker
to call `start()`. This example assumes the command finishes during
the wait. If the wait expires first, the command can keep running.

```mermaid
sequenceDiagram
    participant P as Framework parent
    participant W as Worker
    participant A as Agent
    W->>A: Inspect assigned target
    A-->>W: Instance and readiness
    W->>P: Request ID, instance and inputs
    P->>P: Save with assignment
    P-->>W: Authorize submission
    W->>A: Start once
    A-->>W: Process ID
    W->>P: Report ID before waiting
    W->>A: Wait without output
    A-->>W: Finished process
    W->>P: Report outcome
    P->>P: Save before collection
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

## Choose an evidence collection method

| What you need | Start here | After a disconnect |
| --- | --- | --- |
| A job directory and inputs | [Prepare a workspace](#prepare-a-workspace-and-collect-evidence) and [upload files](#upload-a-file) | Check ownership and whether the write took effect. |
| A stable artifact | [Resume a download](#resume-a-file-download) | Resume from saved bytes and verify the whole file. |
| Several result files | [Collect an archive](#collect-a-directory-archive) | Restart the archive from the beginning. |
| Command output after exit | [Retrieve captured output](#retrieve-captured-output) | Keep the inline prefix and read from the saved offset. |
| Command output during execution | [Follow live output](#follow-live-output) | Resume each stream at its own offset. |
| Application logs, including rotated files | [Collect](#collect-application-logs) or [follow continuously](#follow-application-logs-continuously) | Resume the same paths from the last committed cursor. |

Use an open [client context](#run-a-command) named `agent` for each recipe.
The first command closes its client when the `with` block ends. Run the
recipe inside that block or open a new client. For file
and log examples, set the [workspace paths](#prepare-a-workspace-and-collect-evidence)
first. For output, use the [verified process ID](#recover-a-lost-response).
Keep the assignment stable and verify it again before resuming. File calls
do not bind to an agent instance. Reserve a private local directory for
each run with one writer per destination. The download and archive examples
allow replacing a previous copy there only after verification.

Record the command outcome, each required artifact and any gaps separately.
A successful read cannot prove that every intended write succeeded. The
[example CLI](../examples/controller/README.md#standalone-file-transfers)
adds retries and its own publication rules. The library makes one attempt.

## Prepare a workspace and collect evidence

Use `Path` for local files. Build absolute remote paths with the target's
syntax, even when the controller runs a different OS. The file and log
recipes use these paths under an assigned, writable parent. Substitute a
unique directory name for each job.

```python
from pathlib import PurePosixPath, PureWindowsPath

parent = (
    PureWindowsPath(r"C:\jobs")
    if info.os == "windows"
    else PurePosixPath("/var/tmp/jobs")
)
job = parent / "run-42"
inputs = job / "input"
results = job / "results"
```

Here `info` is the [verified inspection](#inspect-a-target). Check capacity
on the existing parent before creating anything. `FilesystemSpace` reports
what the serving account can use. Zero available bytes is valid and a
check reserves no space.

```python
space = agent.files.space(str(parent))
print(space.available_bytes, space.total_bytes)
```

Use `exclusive=True` when a job needs a fresh directory. The agent creates
missing parents and refuses any existing entry at the final path with
`409 already_exists`. For a reusable directory, omit the option. Existing
contents survive and `DirectoryResult.created` is false.

```python
agent.files.mkdir(str(job), exclusive=True)
agent.files.mkdir(str(results))
```

Creation does not lock the directory. If the reply is lost, a conflict
on a later attempt cannot tell you who created it. Keep ownership and
retry decisions in the framework.

### Upload a file

Pass bytes for small inputs. The target creates missing directories only
when you request it.

```python
result = agent.files.write(
    str(inputs / "config.json"), b'{"runs": 3}', create_parents=True
)
print(result.info.path, result.created, result.sha256)
```

For larger files, open the local source in binary mode. Supply the number
of bytes to read from its current position. The client leaves it open.

```python
import os
from pathlib import Path

with Path("test-program").open("rb") as source:
    result = agent.files.write(
        str(inputs / "test-program"),
        source,
        size=os.fstat(source.fileno()).st_size,
        create_parents=True,
        mode=0o755,
    )
```

Uploading to a link to a regular file replaces the link itself.
A dangling link becomes a new file. A link to a directory is refused.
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

### Inspect files and available space

[Check space](#prepare-a-workspace-and-collect-evidence) on an existing directory.
Read operations such as `stat` and `checksum` follow symbolic links.
After [uploading](#upload-a-file), inspect the configuration file.

```python
item = agent.files.stat(str(inputs / "config.json"))
if item.type == "file":
    digest = agent.files.checksum(item.path, read_timeout=300)
    print(digest.path, digest.size, digest.sha256)
```

Each call returns a fresh immutable snapshot.
`FileInfo.modified_at` preserves the UTC timestamp
as text, including fractional seconds. `mode` is a four-digit octal string
when reported and `None` on Windows.

The agent reads the entire file for `checksum()` without sending progress.
Set `read_timeout` in seconds to allow a longer wait for this request
alone. Omit it or pass `None` to use the client default. The connection
timeout and concurrent requests are unaffected. Use `FileChecksum.size`
with its SHA-256 digest because the file can change after `stat()`.
A missing path raises `AgentError` with code `file_not_found`.

## Collect artifacts

The following examples assume the workload writes to `results`.

### List results

After the command finishes, list the immediate entries or pass
`recursive=True` to descend into subdirectories.

```python
listing = agent.files.list(str(results), recursive=True)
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

### Resume a file download

Use `agent.files.read(path, offset=0)` inside an open client context.
It returns a `ReadStream`, the same single-reader iterator as captured
stdout and stderr. Each call opens one HTTPS response and yields raw
bytes in chunks of at most 64 KiB. Use a `with` block to release the
connection even if you stop reading early.

Wait for the producer to finish. Save the assignment, source path,
expected size and digest with the job **once**, before the first attempt.
Use a stable source throughout. A replacement can have the same size.

```python
source = str(results / "crash.dmp")
expected = agent.files.checksum(source, read_timeout=300)
```

On every attempt use the original expectation. Resume only a partial
reserved for this artifact. Close the writer before hashing so the check
includes the saved prefix and any buffered bytes.

```python
from hashlib import file_digest
from pathlib import Path

destination = Path("crash.dmp")
partial = Path("crash.dmp.part")
with partial.open("ab") as writer:
    with agent.files.read(source, offset=writer.tell()) as stream:
        if stream.end_offset != expected.size:
            raise ValueError("Remote file size changed")
        for chunk in stream:
            if writer.write(chunk) != len(chunk):
                raise OSError("Short local write")

with partial.open("rb") as saved:
    digest = file_digest(saved, "sha256").hexdigest()
if partial.stat().st_size != expected.size or digest != expected.sha256:
    raise ValueError("Download differs from the original artifact")
partial.replace(destination)
```

`end_offset` is the absolute byte position after the last byte in the
response. It is available before iteration and remains available after
an error. Starting at EOF succeeds with no chunks. Starting beyond EOF
raises `AgentError` with HTTP 416 and code `offset_out_of_range`.

After a disconnect, reopen the partial file and resume from its actual
length. A destination may have saved only part of the last chunk. The
client leaves retries and publication of the completed file to you.

The response ends at the size seen at open. Appends do not extend it,
but a rewrite can change unread bytes. On mismatch, preserve the partial,
investigate the source and start fresh with a separate destination.
Metadata alone saves a full read on each side at the cost of missing
same-size changes or local corruption.

### Collect a directory archive

After the workload stops writing, collect a directory in one request.
The agent streams an uncompressed tar. Save it to a temporary file so
an interruption leaves any previous collection intact.

```python
import tarfile
from pathlib import Path
from tempfile import TemporaryDirectory

destination = Path("results.tar")
with TemporaryDirectory(dir=destination.parent) as staging:
    pending = Path(staging) / destination.name
    with (
        pending.open("wb") as tmp,
        agent.files.archive(
            str(results), include=["logs/**", "**/*.json"], exclude=["logs/debug/**"]
        ) as archive,
    ):
        for chunk in archive:
            if tmp.write(chunk) != len(chunk):
                raise OSError("Short archive write")
    with tarfile.open(pending, "r:") as contents:
        if not contents.getmember("summary.json").isfile():
            raise ValueError("Expected a regular summary.json")
    pending.replace(destination)
```

The agent follows a link at the archive root. The staged check raises
`KeyError` if the summary is missing and rejects a link in its place.
Selected child symlinks are stored as links. No extraction is necessary.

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

## Collect command output

### Retrieve captured output

Use `agent.processes.stdout(process_id, offset=0)` or `stderr` for a
finite snapshot. Opening the stream makes one request. Read it inside
a `with` block so an early exit closes the response. Each chunk contains
raw bytes. A running process can write more after the snapshot.

For a finished process, save the outcome first. Set `process_id = process.id`
from [the first command](#run-a-command) or use the ID saved at submission.
Fetch the snapshot inside an open client context as shown here.
Reserve a separate file per process and stream.
Write the inline prefix only on the first attempt.

```python
from pathlib import Path

from remote_agent import InvalidOutput

result = agent.processes.get(process_id, include_output=True)
if isinstance(result.stdout, InvalidOutput):
    raise RuntimeError(result.stdout.reason)
if result.stdout is None:
    raise RuntimeError("stdout was not captured separately")
expected_end = result.stdout.size
local = Path("stdout.bin")
with local.open("xb") as destination:
    destination.write(result.stdout.data or b"")
```

Run this part for the remainder and after each disconnect.

```python
with local.open("ab") as destination:
    with agent.processes.stdout(process_id, offset=destination.tell()) as output:
        if output.end_offset < expected_end:
            raise RuntimeError("Captured output shrank")
        expected_end = output.end_offset
        for chunk in output:
            if destination.write(chunk) != len(chunk):
                raise OSError("Short output write")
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

### Follow live output

For live capture instead of a finite read, open `follow_stdout()` or
`follow_stderr()` after submission with the verified `process_id`. Opening
waits for the agent to accept the request, even if the command is quiet.
Use one reader and keep the client and stream open for the entire loop.

```python
from pathlib import Path

from remote_agent import OutputData, OutputHeartbeat

with Path("stdout.bin").open("ab") as destination:
    saved = destination.tell()
    with agent.processes.follow_stdout(process_id, offset=saved) as output:
        for event in output:
            match event:
                case OutputData(offset, data):
                    if destination.write(data) != len(data):
                        raise OSError("short output write")
                    saved = offset + len(data)
                case OutputHeartbeat():
                    continue
```

Normal exhaustion means the process finished and the agent sent through
the file end it observed. Later writes by surviving helpers can still
extend the file. Use a destination reserved for this process and stream.
After a disconnect, verify the target and process and resume from the bytes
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

Use 1 to 64 absolute target paths or wildcard patterns. Include rotated
names. A file that appears and disappears between observations can go
unseen. Resume checks up to the last 256 delivered bytes, so earlier
edits alone can go undetected.

```mermaid
flowchart TD
    A[New job log] -->|Read from beginning| C{Need live updates?}
    B[Shared log] -->|Baseline before launch| C
    C -->|Yes| D[Open follow in a reader]
    D --> E[Run command while saving batches]
    E --> F[Cancel follow and join reader]
    C -->|No| G[Run command]
    G --> H[Collect from last saved cursor]
    F --> H
    H --> I[Check required files and report gaps]
```

Choose **one** starting point. For a fresh job directory the producer
may create the log after launch. Include its entire history.

```python
paths = [str(results / "application.log*")]
cursor: str | None = None
```

For an existing shared log, use a baseline instead to skip previous
history. Substitute the target's actual paths.

```python
paths = ["/var/log/app.log*"]
before = agent.logs.baseline(paths)
if not any(file.path == "/var/log/app.log" for file in before.files):
    raise RuntimeError("Required log missing")
cursor = before.cursor
```

A baseline records each file's end individually. Check required files
because an unreadable wildcard directory can look empty. Reported problems
raise `IncompleteBaselineError` with all `LogError` observations in
`errors` and no usable cursor. Retain the chosen starting point with the
assignment and exact paths. Never take a new baseline to resume a run.

### Follow application logs continuously

Skip to [final collection](#finish-log-collection) if live updates are
unnecessary. Otherwise open the stream in a reader thread before launch.
Opening confirms acceptance. The first filesystem scan may still be pending.
Have the framework give the controlling thread access to `logs` for
cancellation. Pass the reader the chosen starting cursor.

```python
from remote_agent import StreamCancelledError

with agent.logs.follow(paths, cursor=cursor, heartbeat_seconds=5) as logs:
    try:
        for batch in logs:
            save_batch(batch.events, batch.cursor)
            cursor = batch.cursor
    except StreamCancelledError:
        pass
```

`save_batch` is a framework function in these examples. Commit the events
and opaque cursor together, including empty batches that can advance the
cursor. Save raw bytes or checkpoint partial records because a batch can
split a UTF-8 character. If a local write fails, reconcile any partial
evidence before replay. After a disconnect, resume with the last committed
cursor on the same target and paths. If the agent rejects it with
`AgentError`, investigate the gap before choosing a new starting point.

Continuous following has no normal end. Even a clean HTTP end raises
`ProtocolError`. A broken connection or timeout raises a
`TransientTransportError` subclass. Completed batches remain valid.
Choose a heartbeat of 1–300 whole seconds (default 5). Allow more time
in the client or per-call `read_timeout` for inactivity.

### Finish log collection

When the command finishes, call `logs.cancel()` from the controlling
thread if following live. Let the reader finish saving its current batch,
join it and reload `cursor` from the framework checkpoint. If the reader
cannot stop within the framework deadline, report incomplete collection
and avoid starting a competing writer. Cancellation cannot interrupt opening a
request or writing to local storage.

For either path, run this final pass under a separate framework deadline.
Supply the same framework [`save_batch` function](#follow-application-logs-continuously)
and paths. With no saved batches, use the [original starting point](#collect-application-logs).

```python
with agent.logs.collect(paths, cursor=cursor) as logs:
    for batch in logs:
        save_batch(batch.events, batch.cursor)
        cursor = batch.cursor
```

Only normal exhaustion confirms the pass finished. An interrupted batch
is discarded. A busy writer can prevent exhaustion. Use `logs.cancel()`
from another thread after opening if the deadline expires. A read timeout
limits inactivity only. The [example controller](../examples/controller/README.md#live-output-and-logs)
uses a single writer and ignores late reader messages during this handoff.

### Account for known gaps

File numbers start fresh in each response. Have `save_batch` start a
new segment or record a response ID on each follow, reconnect and final
collection so that reused file numbers stay distinct. Record gaps even
when later collection succeeds. Report “no known gaps” only after checking for the
required files and reviewing these events.

Within a response, track `LogFound` and `LogRenamed` by file number.
`LogData` carries raw bytes, offset and the last announced path. Two
files may share a name during rotation. Order is per file. Data from
the replacement can arrive before the old file finishes draining.
`LogRotated` and `LogRemoved` give final offsets. Review `LogLost`,
`LogTruncated` and `LogError` for gaps. After a numbered error, reading
may resume or the file may be retired silently.

A `LogError` without a path means the file limit prevented the agent
from accounting for every match at that cursor. Keep this warning even
if a later batch in the same collection delivers more files.

A `LogError` with a path and no file number can mean that the agent
found a saved file but could not reopen it or verify its previous bytes.
Keep the batch cursor even for a one-shot collection. It can retain that
position while other logs advance. Continuous following retries. If the
old file is unreadable when a replacement takes its name and no other
name matches, the agent reports abandonment and drops the old position.

The decoder limits each group to 65,536 frames, 16 MiB of JSON headers
(4 MiB per line) and strictly less than 1 MiB plus 64 KiB of payload
(64 KiB per frame). These limits include skipped frames and apply across
the entire baseline. Each response allows 65,536 distinct file numbers
and 16 MiB of retained UTF-8 paths including unresolved read failures.
The agent follows at most 256 files simultaneously. Exceeding a decoder
limit raises `ProtocolError`.

## Clean up

Remove remote files and process records only after saving the evidence
and reconciling outstanding work. A finished process can still have
[surviving helpers](../docs/operations.md#unconfirmed-cleanup).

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

### Manage tracked processes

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

From the repository root, check coverage and exercise the installed wheel.
On Linux and macOS, `make integration` runs the installed-wheel test alone.
For verbose results in a POSIX shell, run both checks directly.

```sh
go test -count=1 -v -run '^TestPythonOperationCoverage$' ./acceptance &&
PYTHON_CLIENT_INTEGRATION=1 go test -count=1 -v -run '^TestPythonClient$' ./acceptance
```

In PowerShell, restore the previous setting after the test so ordinary
Go runs keep their usual coverage.

```powershell
$previous = $env:PYTHON_CLIENT_INTEGRATION
try {
    go test -count=1 -v -run '^TestPythonOperationCoverage$' ./acceptance
    if ($LASTEXITCODE -ne 0) { throw 'Operation coverage check failed' }
    $env:PYTHON_CLIENT_INTEGRATION = '1'
    go test -count=1 -v -run '^TestPythonClient$' ./acceptance
    if ($LASTEXITCODE -ne 0) { throw 'Installed-wheel test failed' }
} finally {
    $env:PYTHON_CLIENT_INTEGRATION = $previous
}
```

Check both tests for `PASS`. Under `TestPythonClient`, confirm passes for
`consumer`, `controller`, `workload`, `workload/failures` and `workload-restart`.
Without the environment setting the integration test skips and Go can
still report success.

[`TestPythonOperationCoverage`](../acceptance/python_client_test.go)
checks that OpenAPI operation IDs match the entries in a Go table and
that each entry names client calls and scenarios. It does not run those
scenarios. To verify behavior,
`TestPythonClient` installs the wheel outside the checkout, type-checks
the consumer and runs the consumer and both examples against real agents
with that wheel. Use `-count=1` because Go's test cache misses Python changes.
