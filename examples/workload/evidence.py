"""Collect a finished executor's evidence within one independent time budget."""

from contextlib import nullcontext
from pathlib import Path, PurePath
from queue import Empty, SimpleQueue
from threading import Thread
from time import monotonic

from framework import Result, Workload, evaluate
from observer import Observer
from remote_agent import Client, RemoteAgentError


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
    observer: Observer | None = None,
) -> Result:
    """Drain evidence, leaving a supplied live observer open for its owner."""
    unknown = Result(exit_code, "indeterminate", False)
    if exit_code == 2:
        return unknown
    deadline = monotonic() + timeout_seconds
    try:
        with (
            nullcontext(observer)
            if observer is not None
            else Observer(client, work, remote / "events.jsonl", local / "events.jsonl")
        ) as writer:
            complete = writer.drain(deadline)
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
