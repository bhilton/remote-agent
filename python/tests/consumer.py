"""Exercise the installed wheel in an isolated downstream application."""

import hashlib
import json
import os
import subprocess
import sys
import tarfile
from collections.abc import Iterator
from concurrent.futures import ThreadPoolExecutor
from contextlib import contextmanager
from dataclasses import asdict
from importlib.metadata import distribution
from io import BytesIO
from pathlib import Path
from threading import Barrier
from time import monotonic, sleep
from typing import assert_type
from unittest.mock import patch

from urllib3 import HTTPResponse

import remote_agent
from remote_agent import (
    AgentError,
    AgentInfo,
    ArchiveStream,
    Capture,
    CapturedOutput,
    Client,
    DirectoryResult,
    FileChecksum,
    FileInfo,
    FileListing,
    FilesystemSpace,
    InvalidOutput,
    LogBaseline,
    LogBatch,
    LogData,
    LogFound,
    LogRotated,
    LogStream,
    LogTruncated,
    OutputData,
    OutputHeartbeat,
    OutputStream,
    Process,
    ProcessPage,
    ReadStream,
    StartRequest,
    StreamCancelledError,
    TLSError,
    TransientTransportError,
    UploadSourceError,
    VersionMismatchError,
    WriteResult,
    new_request_id,
)


@contextmanager
def _expect_agent_error(status: int, code: str) -> Iterator[None]:
    try:
        yield
    except AgentError as exc:
        assert (exc.status, exc.code) == (status, code)
    else:
        raise AssertionError(f"expected HTTP {status} with {code}")


def _logs(agent: Client, root: Path) -> None:
    log = root / "app +%.log"
    paths = [str(root / "*.absent"), str(log)]
    empty = assert_type(agent.logs.baseline([str(root / "*.absent")]), LogBaseline)
    assert empty.cursor and not empty.files
    with agent.logs.collect([str(root / "*.absent")], cursor=empty.cursor) as stream:
        assert [batch.events for batch in stream] == [()]

    log.write_bytes(b"history")
    baseline = agent.logs.baseline(paths)
    (original,) = baseline.files
    assert isinstance(original, LogFound) and original.offset == 7
    with log.open("ab") as writer:
        writer.write(b"tail")
    log.rename(root / "app.old")
    payload = bytes(range(256)) * 8192
    log.write_bytes(payload)
    # Both files can be announced under the same path while the old one drains.
    with assert_type(
        agent.logs.collect(paths, cursor=baseline.cursor), LogStream
    ) as logs:
        first = assert_type(next(logs), LogBatch)
    old, new = (e for e in first.events if isinstance(e, LogFound))
    assert old.path == new.path == str(log) and old.file != new.file
    assert LogRotated(old.file, 11) in first.events
    data = [e for e in first.events if isinstance(e, LogData)]
    assert all(e.path == str(log) for e in data)
    assert b"".join(e.data for e in data if e.file == old.file) == b"tail"
    prefix = b"".join(e.data for e in data if e.file == new.file)
    assert 0 < len(prefix) < len(payload)
    with agent.logs.collect(paths, cursor=first.cursor) as resumed:
        batches = list(resumed)
    assert (
        prefix
        + b"".join(
            e.data for batch in batches for e in batch.events if isinstance(e, LogData)
        )
        == payload
    )

    log.write_bytes(b"x")
    with agent.logs.collect(paths, cursor=batches[-1].cursor) as truncated:
        found, reset, chunk = (e for batch in truncated for e in batch.events)
    assert isinstance(found, LogFound) and found.offset == len(payload)
    assert reset == LogTruncated(found.file)
    assert isinstance(chunk, LogData) and chunk.offset == 0 and chunk.data == b"x"
    with _expect_agent_error(400, "invalid_cursor"):
        agent.logs.collect(paths, cursor="!")


def _files(agent: Client, root: Path) -> None:
    path = root / "input +#%& 雪.bin"
    payload = bytes(range(256))
    path.write_bytes(payload)
    target = f"{root}/./{path.name}"
    info = assert_type(agent.files.stat(target), FileInfo)
    assert (info.path, info.type, info.size) == (str(path), "file", len(payload))
    assert info.modified_at and (info.mode is None) == (sys.platform == "win32")
    assert agent.files.stat(str(root)).type == "directory"
    space = assert_type(agent.files.space(str(root)), FilesystemSpace)
    assert space.total_bytes > 0 and space.available_bytes >= 0
    digest = assert_type(agent.files.checksum(target), FileChecksum)
    assert (digest.path, digest.size) == (str(path), len(payload))
    assert digest.sha256 == hashlib.sha256(payload).hexdigest()
    path.unlink()
    with _expect_agent_error(404, "file_not_found"):
        agent.files.stat(target)


def _write_file(agent: Client, root: Path) -> None:
    path = root / "uploads" / "input +#%& 雪.bin"
    target = f"{root}/./uploads/{path.name}"
    created = assert_type(
        agent.files.write(target, b"", create_parents=True, mode=0o750), WriteResult
    )
    assert created.created and created.info.path == str(path)
    assert created.info.mode == (None if sys.platform == "win32" else "0750")
    assert created.info.size == 0 and created.sha256 == hashlib.sha256(b"").hexdigest()

    payload = bytes(range(256)) * 1025
    with BytesIO(b"!" + payload + b"suffix") as source:
        source.seek(1)
        result = assert_type(
            agent.files.write(target, source, size=len(payload)), WriteResult
        )
        assert source.read() == b"suffix"
    assert not result.created and result.info.size == len(payload)
    assert result.sha256 == hashlib.sha256(payload).hexdigest()
    assert result.info.mode == created.info.mode

    # A short local source must not publish the prefix over a good file.
    try:
        agent.files.write(target, BytesIO(b"short"), size=10)
    except UploadSourceError:
        pass
    else:
        raise AssertionError("expected premature EOF")
    with agent.files.read(target) as stream:
        assert b"".join(stream) == payload
    # The aborted PUT may still be removing its temporary sibling.
    # Leave the directory for harness teardown.
    path.unlink()


def _archive(agent: Client, root: Path) -> None:
    tree = root / "results +#%& 雪"
    logs = tree / "logs"
    logs.mkdir(parents=True)
    payload = bytes(range(256)) * 1025
    (logs / "data.bin").write_bytes(payload)
    (logs / "skip").touch()
    (tree / "top.log").touch()
    (tree / "other").touch()
    target = str(tree)
    with assert_type(agent.files.archive(target), ArchiveStream) as partial:
        assert 0 < len(next(partial)) <= 65536
    assert list(partial) == []

    with agent.files.archive(
        target, include=["logs/**", "**/*.log"], exclude=["logs/skip"]
    ) as stream:
        data = b"".join(stream)
    with tarfile.open(fileobj=BytesIO(data), mode="r:") as tar:
        assert sorted(tar.getnames()) == ["logs", "logs/data.bin", "top.log"]
        member = tar.extractfile("logs/data.bin")
        assert member is not None and member.read() == payload

    with (
        agent.files.archive(target, include=["missing"]) as empty,
        tarfile.open(fileobj=BytesIO(b"".join(empty)), mode="r:") as tar,
    ):
        assert not tar.getmembers()
    with _expect_agent_error(400, "invalid_request"):
        agent.files.archive(target, include=["../*"])


def _read_file(agent: Client, root: Path) -> None:
    path = root / "data +#%& 雪.bin"
    target = str(path)
    payload = bytes(range(256)) * 1025 + b"end"
    path.write_bytes(payload)
    with assert_type(agent.files.read(target), ReadStream) as stream:
        assert stream.end_offset == len(payload)
        first = next(stream)
        assert 0 < len(first) <= 65536
        assert agent.files.stat(target).size == len(payload)
        # The destination can save fewer bytes than the stream delivered.
        second = next(stream)
        retained = first + second[: len(second) // 2]

    assert agent.inspect().version
    with agent.files.read(target, offset=len(retained)) as resumed:
        assert resumed.end_offset == len(payload)
        recovered = retained + b"".join(resumed)
    assert recovered == payload
    assert hashlib.sha256(recovered).hexdigest() == agent.files.checksum(target).sha256

    with agent.files.read(target, offset=len(payload)) as eof:
        assert eof.end_offset == len(payload) and list(eof) == []
    with (
        _expect_agent_error(416, "offset_out_of_range"),
        agent.files.read(target, offset=len(payload) + 1),
    ):
        pass
    path.write_bytes(b"")
    with agent.files.read(target) as empty:
        assert empty.end_offset == 0 and list(empty) == []


def _directories(agent: Client, root: Path) -> None:
    files = agent.files
    workspace = root / "tree +#%& 雪"
    nested = workspace / "nested"
    created = assert_type(files.mkdir(str(nested), exclusive=True), DirectoryResult)
    assert created.created and created.info.type == "directory"
    assert created.info.path == str(nested)
    payload = nested / "a.bin"
    payload.write_bytes(b"abc")
    assert not files.mkdir(str(nested)).created
    with _expect_agent_error(409, "already_exists"):
        files.mkdir(str(nested), exclusive=True)

    shallow = assert_type(files.list(str(workspace)), FileListing)
    assert shallow.complete and tuple(item.path for item in shallow.entries) == (
        str(nested),
    )
    tree = files.list(str(workspace), recursive=True)
    assert tree.complete
    assert [(item.path, item.type, item.size) for item in tree.entries] == [
        (str(nested), "directory", 0),
        (str(payload), "file", 3),
    ]
    with _expect_agent_error(409, "directory_not_empty"):
        files.remove(str(workspace))
    assert payload.read_bytes() == b"abc"
    files.remove(str(workspace), recursive=True)
    assert not workspace.exists()
    with _expect_agent_error(404, "file_not_found"):
        files.remove(str(workspace))
    files.remove(str(workspace), missing_ok=True)


def _file_workflow(agent: Client, instance: str, steps: list[str], root: Path) -> None:
    workspace = root / "job"
    source = workspace / "input.bin"
    result = workspace / "result.bin"
    files = agent.files
    files.mkdir(str(workspace), exclusive=True)
    data = bytes(range(256)) * 257
    files.write(str(source), data)
    request = StartRequest(
        request_id=new_request_id(),
        expected_instance_id=instance,
        argv=[*steps, f"hold:{result}", f"repeat:2:{source}", "release:"],
    )
    process = agent.processes.start(request, wait_seconds=15)
    assert process.outcome == "exited" and process.exit_code == 0
    digest = files.checksum(str(result), read_timeout=10)
    with files.read(str(result), offset=len(data)) as suffix:
        assert b"".join(suffix) == data
    with files.archive(str(workspace), include=[result.name]) as archive:
        content = b"".join(archive)
    with tarfile.open(fileobj=BytesIO(content), mode="r:") as tar:
        assert tar.getnames() == [result.name]
        member = tar.extractfile(result.name)
        assert member is not None
        saved = member.read()
        assert saved == data * 2 and hashlib.sha256(saved).hexdigest() == digest.sha256
    files.remove(str(workspace), recursive=True)
    with _expect_agent_error(404, "file_not_found"):
        files.stat(str(workspace))


def _live_logs(
    agent: Client, instance: str, steps: list[str], root: Path, relay: str
) -> None:
    log = root / "commands.ndjson"
    paths = [str(log)]
    block = root / "payload"
    record = b'{"value":"' + b"z" * (512 << 10) + b'"}\n'
    block.write_bytes(record)
    append, rotate = root / "append", root / "rotate"
    request = StartRequest(
        request_id=new_request_id(),
        expected_instance_id=instance,
        argv=[
            *steps,
            f"hold:{log}",
            r"put:1\n",
            f"await:{append}",
            f"repeat:1:{block}",
            "release:",
            f"await:{rotate}",
            f"move:{log}>{log}.1",
            f"hold:{log}",
            r"put:2\n",
            "release:",
            f"await:{root / 'done-logs'}",
        ],
        timeout_seconds=60,
        grace_seconds=0,
    )
    saved = bytearray()
    cursor = ""
    rotated = False
    deadline = monotonic() + 40

    def retain(batch: LogBatch) -> None:
        nonlocal cursor, rotated
        assert monotonic() < deadline
        for event in batch.events:
            if isinstance(event, LogData):
                saved.extend(event.data)
            elif isinstance(event, LogRotated):
                rotated = True
            else:
                assert isinstance(event, LogFound), event
        cursor = batch.cursor

    commands = agent.processes
    pid = ""
    try:
        with (
            Client(
                relay,
                ca=root / "agent-ca.crt",
                cert=root / "client.crt",
                key=root / "client.key",
                read_timeout=10,
            ) as observer,
            assert_type(
                observer.logs.follow(paths, heartbeat_seconds=1), LogStream
            ) as logs,
        ):
            quiet = next(logs)
            assert quiet.cursor and not quiet.events
            pid = commands.start(request).id
            while not saved:
                retain(next(logs))
            assert saved == b"1\n"
            append.touch()
            try:
                while True:
                    batch = next(logs)
                    assert not batch.events
                    retain(batch)
            except remote_agent.AgentConnectionError:
                pass

        with agent.logs.follow(paths, cursor=cursor, heartbeat_seconds=20) as resumed:
            expected = b"1\n" + record
            while len(saved) < len(expected):
                retain(next(resumed))
            assert saved == expected
            assert not rotated
            rotate.touch()
            expected += b"2\n"
            while not rotated or len(saved) < len(expected):
                retain(next(resumed))
            assert saved == expected

            def stop() -> None:
                try:
                    assert agent.inspect().instance_id == instance
                    assert commands.get(pid).state != "finished"
                    commands.stop(pid)
                    assert commands.wait(pid, timeout_seconds=15).outcome == "stopped"
                finally:
                    resumed.cancel()

            with ThreadPoolExecutor(1) as pool:
                started = monotonic()
                pending = pool.submit(stop)
                try:
                    while True:
                        retain(next(resumed))
                except StreamCancelledError:
                    pass
                pending.result()
                assert monotonic() - started < 18, "cancel waited for heartbeat"
        # A separate producer can write after the tracked command exits.
        with log.open("ab") as writer:
            writer.write(b"3\n")
        with agent.logs.collect(paths, cursor=cursor) as drain:
            for batch in drain:
                retain(batch)
        assert saved == expected + b"3\n"
    finally:
        if pid and commands.get(pid).state != "finished":
            commands.stop(pid)


def _read_ready(stream: OutputStream) -> None:
    prefix = bytearray()
    deadline = monotonic() + 15
    for event in stream:
        assert monotonic() < deadline, "command did not become ready"
        if isinstance(event, OutputData):
            prefix.extend(event.data)
            if len(prefix) >= len(b"ready"):
                break
    assert prefix == b"ready"


def _live_output(agent: Client, instance: str, steps: list[str], root: Path) -> None:
    commands = agent.processes
    request = StartRequest(
        request_id=new_request_id(),
        expected_instance_id=instance,
        argv=[*steps, "bytes:", "err:ready", f"await:{root / 'live-release'}"],
        timeout_seconds=60,
        grace_seconds=0,
    )
    pid = commands.start(request).id
    try:
        with assert_type(
            commands.follow_stdout(pid, heartbeat_seconds=1), OutputStream
        ) as output:
            saved = bytearray()
            for event in output:
                if isinstance(event, OutputData):
                    assert event.offset == len(saved)
                    saved.extend(event.data)
                elif saved:
                    assert isinstance(event, OutputHeartbeat)
                    break
            assert saved == bytes(range(256))

        with (
            commands.follow_stderr(pid, heartbeat_seconds=20) as errors,
            ThreadPoolExecutor(1) as pool,
        ):
            _read_ready(errors)

            def interrupt() -> None:
                try:
                    assert agent.inspect().instance_id == instance
                finally:
                    errors.cancel()

            started = monotonic()
            pending = pool.submit(interrupt)
            try:
                next(errors)
            except StreamCancelledError:
                pass
            else:
                raise AssertionError("quiet stream did not wake on cancellation")
            pending.result()
            assert monotonic() - started < 15, "cancel waited for heartbeat"
            assert list(errors) == []

        assert commands.get(pid).state != "finished"
        with commands.follow_stdout(pid, offset=128) as resumed:
            commands.stop(pid)
            tail = b"".join(e.data for e in resumed if isinstance(e, OutputData))
            assert tail == saved[128:]
        assert commands.wait(pid, timeout_seconds=15).outcome == "stopped"
    finally:
        if commands.get(pid).state != "finished":
            commands.stop(pid)


def _commands(agent: Client, instance: str, steps: list[str], root: Path) -> None:
    commands = agent.processes

    def request(*args: str) -> StartRequest:
        return StartRequest(
            request_id=new_request_id(),
            expected_instance_id=instance,
            argv=[*steps, *args],
        )

    short = commands.start(
        request("bytes:", "err:problem", "exit:7"), wait_seconds=15, include_output=True
    )
    assert short.outcome == "exited" and short.exit_code == 7
    with commands.follow_stderr(short.id, offset=3) as live:
        assert b"".join(e.data for e in live if isinstance(e, OutputData)) == b"blem"
    with _expect_agent_error(416, "offset_out_of_range"):
        commands.follow_stdout(short.id, offset=257)
    expected_stdout = CapturedOutput(size=256, data=bytes(range(256)), more=False)
    expected_stderr = CapturedOutput(size=7, data=b"problem", more=False)
    assert short.stdout == expected_stdout and short.stderr == expected_stderr
    with commands.stderr(short.id, offset=2) as errors:
        assert errors.end_offset == 7 and b"".join(errors) == b"oblem"

    gate = root / "release"
    original = request(f"await:{gate}", "bytes:", "err:problem", "exit:7")
    first = assert_type(commands.start(original), Process)
    try:
        assert first.request_id == original.request_id
        assert commands.wait(first.id, timeout_seconds=0).state != "finished"
        assert commands.get(first.id).outcome is None
    finally:
        gate.touch()
    result = assert_type(commands.wait(first.id, timeout_seconds=15), Process)
    assert result.outcome == "exited" and result.exit_code == 7
    assert isinstance(result.stdout, CapturedOutput) and result.stdout.data is None
    replay = commands.start(original, wait_seconds=0, include_output=True)
    assert replay.id == first.id
    assert replay.stdout == expected_stdout and replay.stderr == expected_stderr

    script = StartRequest(
        request_id=new_request_id(),
        expected_instance_id=instance,
        script="exit 0",
        capture=Capture(stdout="discard", stderr="discard"),
    )
    done = commands.start(script, wait_seconds=15, include_output=True)
    assert done.exit_code == 0 and done.stdout is None and done.stderr is None
    with _expect_agent_error(404, "output_not_captured"):
        commands.follow_stderr(done.id)
    missing = StartRequest(
        request_id=new_request_id(),
        expected_instance_id=instance,
        argv=[str(root / "missing")],
    )
    assert commands.start(missing, wait_seconds=15).outcome == "start_failed"

    # Bound the wait on the target even if the client disconnects.
    deadline = StartRequest(
        request_id=new_request_id(),
        expected_instance_id=instance,
        argv=[*steps, f"await:{root / 'never'}"],
        timeout_seconds=1,
        grace_seconds=0,
    )
    timed = commands.start(deadline, wait_seconds=15)
    assert (
        timed.outcome == "timed_out" and timed.stop and timed.stop.reason == "timeout"
    )

    for rid, expected, code in (
        (original.request_id, instance, "request_id_reused"),
        (new_request_id(), "different", "agent_instance_changed"),
    ):
        try:
            commands.start(
                StartRequest(
                    request_id=rid, expected_instance_id=expected, script="exit 1"
                )
            )
        except AgentError as exc:
            assert (exc.status, exc.code) == (409, code)
        else:
            raise AssertionError(f"expected {code}")


def _invalid_output(agent: Client) -> None:
    """A broken stdout prefix must leave the outcome and stderr usable."""
    # A healthy agent cannot produce this response. Replace only the exchange.
    reply = {
        "id": "tracked",
        "state": "finished",
        "accepted_at": "2026-12-01T00:00:00Z",
        "finished_at": "2026-12-01T00:00:01Z",
        "outcome": "exited",
        "exit_code": 7,
        "argv": ["program"],
        "labels": {},
        "capture": {"stdout": "file", "stderr": "file"},
        "stdout": {"size": 1, "data": "####", "more": False},
        "stderr": {"size": 1, "data": "Qg==", "more": False},
        "grace_seconds": 0,
        "leftover_children": "stop",
        "leftover_children_stopped": 0,
    }
    response = HTTPResponse(
        body=BytesIO(json.dumps(reply).encode()), status=200, preload_content=False
    )
    with patch("urllib3.HTTPSConnectionPool.urlopen", return_value=response) as send:
        result = agent.processes.get("tracked", include_output=True)
        send.assert_called_once()
    assert result.outcome == "exited" and result.exit_code == 7
    assert_type(result.stdout, CapturedOutput | InvalidOutput | None)
    assert isinstance(result.stdout, InvalidOutput)
    assert assert_type(result.stdout.reason, str)
    assert assert_type(result.stdout.size, int | None) == 1
    assert isinstance(result.stderr, CapturedOutput) and result.stderr.data == b"B"


# Leave more than one read beyond the inline prefix for resume and restart.
_BLOCKS = 513
_PREFIX_SIZE = 65536
_EXPECTED_OUTPUT = bytes(range(256)) * _BLOCKS + b"tail"


def _output(agent: Client, instance: str, steps: list[str]) -> None:
    """Recover from an early close, including output beyond the inline prefix."""
    commands = agent.processes
    request = StartRequest(
        request_id=new_request_id(),
        expected_instance_id=instance,
        argv=[*steps, *(["bytes:"] * _BLOCKS), "err:tail"],
        capture=Capture(stderr="stdout"),
    )
    result = commands.start(request, wait_seconds=15, include_output=True)
    assert result.exit_code == 0
    assert isinstance(result.stdout, CapturedOutput) and result.stdout.more
    prefix = result.stdout.data
    assert prefix == _EXPECTED_OUTPUT[:_PREFIX_SIZE]
    with assert_type(
        commands.stdout(result.id, offset=len(prefix)), ReadStream
    ) as stream:
        assert assert_type(stream.end_offset, int) == len(_EXPECTED_OUTPUT)
        first = assert_type(next(stream), bytes)
        assert first and len(first) < len(_EXPECTED_OUTPUT) - len(prefix)
    saved = prefix + first
    with commands.stdout(result.id, offset=len(saved)) as resumed:
        assert resumed.end_offset == stream.end_offset
        assert saved + b"".join(resumed) == _EXPECTED_OUTPUT
    with commands.stdout(result.id, offset=len(_EXPECTED_OUTPUT)) as empty:
        assert empty.end_offset == len(_EXPECTED_OUTPUT) and list(empty) == []
    for open_stream, offset, status, code in (
        (commands.stderr, 0, 404, "output_not_captured"),
        (commands.stdout, len(_EXPECTED_OUTPUT) + 1, 416, "offset_out_of_range"),
    ):
        try:
            with open_stream(result.id, offset=offset):
                raise AssertionError(f"expected {code} on open")
        except AgentError as exc:
            assert (exc.status, exc.code) == (status, code)
    # Give a fresh consumer only the identities the framework would retain.
    print(json.dumps([result.id, request.request_id]))


def _recover(agent: Client, saved: str) -> None:
    """Collect evidence by known process ID after both peers have restarted."""
    process_id, request_id = json.loads(saved)
    result = agent.processes.get(process_id)
    assert result.request_id == request_id
    assert result.outcome == "exited" and result.exit_code == 0
    assert result.stdout == CapturedOutput(size=len(_EXPECTED_OUTPUT))
    with agent.processes.stdout(process_id, offset=_PREFIX_SIZE) as stream:
        assert stream.end_offset == len(_EXPECTED_OUTPUT)
        assert b"".join(stream) == _EXPECTED_OUTPUT[_PREFIX_SIZE:]


@contextmanager
def _worker_stream(
    agent: Client, instance: str, steps: list[str], release: Path
) -> Iterator[tuple[Process, OutputStream]]:
    request = StartRequest(
        request_id=new_request_id(),
        expected_instance_id=instance,
        argv=[*steps, "out:ready", f"await:{release}", "out:continued"],
        timeout_seconds=60,
        grace_seconds=0,
    )
    process = agent.processes.start(request)
    assert process.request_id == request.request_id
    with agent.processes.follow_stdout(process.id) as output:
        _read_ready(output)
        yield process, output


def _workers(
    agent: Client, instance: str, steps: list[str], root: Path, url: str
) -> None:
    release = root / "survivor-release"
    commands = agent.processes
    try:
        with _worker_stream(agent, instance, steps, release) as (process, output):
            child = subprocess.run(
                [sys.executable, "-I", __file__, url, str(root), "child", *steps],
                stdout=subprocess.PIPE,
                timeout=30,
            )
            assert child.returncode == 23, child.returncode
            # Only now can the original stream receive the remaining bytes.
            release.touch()
            tail = bytearray()
            deadline = monotonic() + 15
            for event in output:
                assert monotonic() < deadline, "survivor stream did not finish"
                if isinstance(event, OutputData):
                    tail.extend(event.data)
            assert tail == b"continued"
        result = commands.wait(process.id, timeout_seconds=15)
        assert result.outcome == "exited" and result.exit_code == 0

        pid, request_id = json.loads(child.stdout)
        deadline = monotonic() + 15
        while (abandoned := commands.get(pid)).state == "accepted":
            assert monotonic() < deadline, "missing worker start record"
            sleep(0.02)
        assert abandoned.id == pid and abandoned.request_id == request_id
        assert abandoned.state == "running"
        commands.stop(pid)
        stopped = commands.wait(pid, timeout_seconds=15, include_output=True)
        assert stopped.outcome == "stopped"
        assert stopped.stdout == CapturedOutput(size=5, data=b"ready", more=False)
    finally:
        # Even a child lost before it could report its IDs may have submitted work.
        release.touch()
        (root / "child-release").touch()


def _manage(
    agent: Client, observer: Client, instance: str, steps: list[str], root: Path
) -> None:
    """Stop from the submitting client and from a separate observer."""
    commands = observer.processes
    labels = {"job": "a=b & +%", "task": "Δ"}
    assert not commands.list(labels=labels).processes
    for forced in (True, False):
        ready = root / f"ready-{forced}"
        release = root / f"release-{forced}"
        request = StartRequest(
            request_id=new_request_id(),
            expected_instance_id=instance,
            argv=[
                *steps,
                "out:evidence",
                f"handle:{root / 'asked'}",
                f"mark:{ready}",
                f"await:{release}",
            ],
            labels=labels,
            grace_seconds=0 if forced else 15,
            timeout_seconds=60,
        )
        manager = agent if forced else observer
        with ThreadPoolExecutor(max_workers=1) as pool:
            try:
                if forced:
                    pending = pool.submit(
                        agent.processes.start, request, wait_seconds=20
                    )
                else:
                    started = agent.processes.start(request)
                    pending = pool.submit(agent.processes.wait, started.id)
                # A stop before the helper installs its handler can prevent launch.
                deadline = monotonic() + 15
                while not ready.exists():
                    assert monotonic() < deadline, "helper did not become ready"
                    sleep(0.02)
                assert manager.inspect().instance_id == instance
                # The helper can signal readiness before the runner records its start.
                page = manager.processes.list(labels=labels)
                (process,) = (
                    p for p in page.processes if p.request_id == request.request_id
                )
                assert process.state != "finished"
                with _expect_agent_error(409, "process_not_finished"):
                    manager.processes.remove(process.id)
                with manager.processes.stdout(process.id) as output:
                    assert not pending.done(), "wait completed before stop"
                    stopped = assert_type(manager.processes.stop(process.id), Process)
                    assert stopped.id == process.id and stopped.stop
                    assert stopped.stop.reason == "client"
                    final = pending.result()
                    assert final.id == process.id
                    assert b"".join(output) == b"evidence"
            finally:
                release.touch()
        assert final.outcome == "stopped" and final.stop
        assert final.stop.reason == "client" and final.stop.forced == forced
        if not forced:
            assert final.exit_code == 21
        assert manager.processes.stop(process.id).stop == final.stop

    assert not commands.list(state="running", labels=labels).processes
    for key in labels:
        assert not commands.list(labels={**labels, key: "different"}).processes
    page = assert_type(
        commands.list(state="finished", labels=labels, limit=1), ProcessPage
    )
    assert len(page.processes) == 1 and page.next
    last = commands.list(state="finished", labels=labels, limit=1, after=page.next)
    assert len(last.processes) == 1 and last.next is None
    assert page.processes[0].id < last.processes[0].id == final.id
    for item in (*page.processes, *last.processes):
        evidence = commands.get(item.id, include_output=True)
        assert (
            isinstance(evidence.stdout, CapturedOutput)
            and evidence.stdout.data == b"evidence"
        )
        commands.remove(item.id)
        with _expect_agent_error(404, "process_not_found"):
            commands.get(item.id)


def main() -> None:
    """Exercise agent inspection, files and commands through public types."""
    module = Path(remote_agent.__file__).resolve()
    if not module.is_relative_to(Path(sys.prefix).resolve()):
        raise SystemExit(f"client imported outside the installed environment: {module}")
    package = distribution("remote-agent-client")
    installed = package.version
    if remote_agent.__version__ != installed:
        raise SystemExit(
            f"client version {remote_agent.__version__} disagrees with {installed}"
        )
    if sys.argv[1] == "--check-version":
        _, _, pin, wheel = sys.argv
        expected = os.environ.get("RELEASE_EXPECTED_PYTHON")
        actual = ".".join(map(str, sys.version_info[:2]))
        if expected is not None and actual != expected:
            raise SystemExit(
                f"candidate Python mismatch: got {actual}, want {expected}"
            )
        if installed != pin:
            raise SystemExit(
                f"candidate wheel mismatch: installed {installed}, want {pin}"
            )
        # A resolver override can supply a different build with the same version.
        try:
            record = json.loads(package.read_text("direct_url.json") or "{}")
            url = record["url"]
            if not isinstance(url, str):
                raise ValueError("expected a file URL")
            origin = Path.from_uri(url)
            if not origin.samefile(wheel):
                raise SystemExit(
                    f"candidate wheel origin mismatch: got {origin}, want {wheel}"
                )
        except (KeyError, TypeError, ValueError, OSError) as exc:
            raise SystemExit(
                f"cannot verify candidate wheel origin from direct_url.json: {exc}"
            ) from exc
        return

    url, directory, mode, *steps = sys.argv[1:]
    root = Path(directory)
    ca = "client-ca.crt" if mode == "untrusted" else "agent-ca.crt"
    with Client(
        url,
        ca=root / ca,
        cert=root / "client.crt",
        key=root / "client.key",
        connect_timeout=3,
        read_timeout=30 if mode in {"commands", "workers", "child"} else 5,
    ) as agent:
        try:
            info = assert_type(agent.inspect(), AgentInfo)
        except TLSError:
            if mode == "untrusted":
                return
            raise
        except TransientTransportError:
            if mode == "offline":
                return
            raise
        if mode == "child":
            assert info.instance_id
            with _worker_stream(
                agent, info.instance_id, steps, root / "child-release"
            ) as (process, _):
                print(json.dumps([process.id, process.request_id]), flush=True)
                # Simulate worker loss without closing the stream or the client.
                os._exit(23)
        if mode == "workers":
            assert info.instance_id
            _workers(agent, info.instance_id, steps, root, url)
            return
        if mode == "recover":
            _recover(agent, steps[0])
            return
        if mode == "files":
            _logs(agent, root)
            _files(agent, root)
            _directories(agent, root)
            _read_file(agent, root)
            _write_file(agent, root)
            _archive(agent, root)
            return
        if mode == "commands":
            assert info.instance_id
            relay, *steps = steps
            _live_logs(agent, info.instance_id, steps, root, relay)
            _live_output(agent, info.instance_id, steps, root)
            _file_workflow(agent, info.instance_id, steps, root)
            _commands(agent, info.instance_id, steps, root)
            _output(agent, info.instance_id, steps)
            _invalid_output(agent)
            with Client(
                url, ca=root / ca, cert=root / "client.crt", key=root / "client.key"
            ) as observer:
                _manage(agent, observer, info.instance_id, steps, root)
            return
        assert mode == "inspect"
        assert_type(info.version, str)
        assert_type(info.process_cleanup_ready, bool | None)
        agent.require_version(info, info.version)
        try:
            agent.require_version(info, "different")
        except VersionMismatchError as error:
            assert (error.expected, error.actual) == ("different", info.version)
        else:
            raise AssertionError("accepted a different release")

        # A failed version check must leave inspection available to all workers.
        ready = Barrier(2, timeout=5)

        def inspect() -> AgentInfo:
            ready.wait()
            return agent.inspect()

        with ThreadPoolExecutor(max_workers=2) as pool:
            inspections = [pool.submit(inspect) for _ in range(2)]
            for future in inspections:
                assert future.result() == info
        print(json.dumps({k: v for k, v in asdict(info).items() if v is not None}))


if __name__ == "__main__":
    main()
