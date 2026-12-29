"""Collect a finished executor's evidence within one independent time budget."""

from pathlib import Path, PurePath
from queue import Empty, SimpleQueue
from threading import Thread
from time import monotonic

from framework import CHUNK, Result, Workload, evaluate
from remote_agent import Client, LogData, LogFound, RemoteAgentError


def _events(
    client: Client, path: str, deadline: float, chunks: SimpleQueue[bytes | None]
) -> None:
    end: bytes | None = None
    number = None
    offset = 0
    try:
        with client.logs.collect([path]) as logs:
            for batch in logs:
                if monotonic() >= deadline:
                    return
                for event in batch.events:
                    if isinstance(event, LogFound) and number is None:
                        if event.path != path or event.offset != 0:
                            return
                        number = event.file
                    elif (
                        isinstance(event, LogData)
                        and event.file == number
                        and event.path == path
                        and event.offset == offset
                        and event.data
                    ):
                        offset += len(event.data)
                        if offset > CHUNK:
                            return
                        chunks.put(event.data)
                    else:
                        return
        if number is not None:
            end = b""  # Only normal exhaustion confirms a complete stream.
    except RemoteAgentError:
        pass
    finally:
        chunks.put(end)


def _artifact(
    client: Client,
    path: str,
    size: int,
    deadline: float,
    result: SimpleQueue[bytes | int | None],
) -> None:
    reply: bytes | int | None = None
    try:
        data = bytearray()
        with client.files.read(path) as source:
            actual = source.end_offset
            if actual == size:
                for chunk in source:
                    if monotonic() >= deadline or len(data) + len(chunk) > size:
                        return
                    data.extend(chunk)
        if actual != size:
            reply = actual
        elif len(data) == size:
            reply = bytes(data)
    except RemoteAgentError:
        pass
    finally:
        result.put(reply)


def collect(
    client: Client,
    work: Workload,
    remote: PurePath,
    local: Path,
    exit_code: int | None,
    *,
    timeout_seconds: float,
) -> Result:
    """Save evidence in a fresh local directory. Only this caller writes files."""
    unknown = Result(exit_code, "indeterminate", False)
    if exit_code == 2:
        return unknown
    deadline = monotonic() + timeout_seconds
    chunks: SimpleQueue[bytes | None] = SimpleQueue()
    Thread(
        target=_events,
        args=(client, str(remote / "events.jsonl"), deadline, chunks),
        daemon=True,
    ).start()
    complete = False
    try:
        with (local / "events.jsonl").open("xb") as output:
            while monotonic() < deadline:
                chunk = chunks.get(timeout=max(0, deadline - monotonic()))
                if monotonic() >= deadline or chunk is None:
                    break
                if not chunk:
                    complete = True
                    break
                output.write(chunk)
    except Empty:
        pass
    except OSError:
        return unknown

    def download() -> bool:
        if monotonic() >= deadline:
            raise TimeoutError
        result: SimpleQueue[bytes | int | None] = SimpleQueue()
        name = "artifacts/data.bin"
        Thread(
            target=_artifact,
            args=(client, str(remote / name), work.bytes_to_write, deadline, result),
            daemon=True,
        ).start()
        try:
            data = result.get(timeout=max(0, deadline - monotonic()))
        except Empty as exc:
            raise TimeoutError from exc
        if monotonic() >= deadline or data is None:
            raise OSError("artifact unavailable")
        if isinstance(data, int):
            return False  # Confirmed wrong size, no need to download.
        path = local / name
        path.parent.mkdir()
        path.write_bytes(data)
        return True

    return evaluate(work, local, exit_code, events_complete=complete, download=download)
