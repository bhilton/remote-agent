"""Collect the reference workload's evidence independently of command exit."""

import json
from dataclasses import dataclass
from pathlib import PurePath, PureWindowsPath
from queue import Empty, SimpleQueue
from threading import Thread
from time import monotonic
from typing import TYPE_CHECKING
from uuid import UUID

from remote_agent import AgentError, Client, RemoteAgentError

# The plugin installs workload_sdk as a top-level module. Mypy checks the
# same source under that name because reference is a script directory.
if TYPE_CHECKING:
    from workload_sdk import Mode, decode_result
else:
    from reference.workload_sdk import decode_result


@dataclass(frozen=True)
class Evidence:
    """Retain small reports even if a later read or verification fails."""

    complete: bool
    verdict: str
    files: dict[str, bytes]


def _ready(workspace: PurePath, attempt: str, digest: str) -> bytes:
    interpreter = (
        "Scripts/python.exe" if isinstance(workspace, PureWindowsPath) else "bin/python"
    )
    record = {
        "version": 1,
        "attempt_id": attempt,
        "manifest_sha256": digest,
        "interpreter": "project/.venv/" + interpreter,
        "entry": "project/plugin.py",
    }
    return json.dumps(record, separators=(",", ":")).encode() + b"\n"


_OPERATIONS: dict[str, tuple[Mode, int]] = {
    "A": ("duration", 3000),
    "B": ("timeout", 30000),
    "C": ("timeout", 5000),
}
_MARKERS = ("operations/toolB.term", "operations/childB.term")


def _evaluate(files: dict[str, bytes], complete: bool) -> Evidence:
    # Failure can itself prevent later evidence, e.g. early exit of A
    # prevents the plugin from ever launching C.
    failed = any(name in files for name in _MARKERS)
    for operation, (mode, limit) in _OPERATIONS.items():
        try:
            result = decode_result(
                files[f"operations/{operation}/result.json"], operation, mode, limit
            )
        except KeyError, ValueError, RecursionError:
            complete = False
        else:
            # Only A's child deliberately resists termination.
            if not result.passed or result.forced != (operation == "A"):
                failed = True

    token = files.get("operations/challenge")
    if token is not None:
        if len(token) != 16 or UUID(bytes=token).version != 4:
            failed = True
        for name in ("operations/toolB.reply", "operations/childB.reply"):
            if name in files and files[name] != token:
                failed = True
    if failed:
        return Evidence(complete, "failed", files)
    return Evidence(complete, "passed" if complete else "indeterminate", files)


def collect(
    client: Client,
    workspace: PurePath,
    phase: str,
    attempt: str,
    digest: str,
    seconds: float,
) -> Evidence:
    """Read at most 4 KiB per record within a single phase budget."""
    deadline = monotonic() + seconds
    names = (
        ("ready.json",)
        if phase == "prepare"
        else (
            *(f"operations/{op}/result.json" for op in _OPERATIONS),
            *_MARKERS,
            "operations/challenge",
            "operations/toolB.reply",
            "operations/childB.reply",
        )
    )
    replies: SimpleQueue[tuple[str, bytes | None] | None] = SimpleQueue()

    def read() -> None:
        for name in names:
            if monotonic() >= deadline:
                break
            try:
                path = str(workspace / name)
                if name in _MARKERS:
                    # The plugin checks before C. A later stop still matters.
                    client.files.stat(path)
                    replies.put((name, b""))
                    continue
                with client.files.read(path) as source:
                    if source.end_offset <= 4096:
                        data = b"".join(source)
                        if len(data) == source.end_offset:
                            replies.put((name, data))
            except AgentError as exc:
                if (
                    name in _MARKERS
                    and exc.status == 404
                    and exc.code == "file_not_found"
                ):
                    replies.put((name, None))
            except RemoteAgentError:
                continue
        replies.put(None)

    # A stalled stream can outlive the budget. Only the caller retains files.
    files: dict[str, bytes] = {}
    observed = 0
    Thread(target=read, daemon=True).start()
    while monotonic() < deadline:
        try:
            reply = replies.get(timeout=max(0, deadline - monotonic()))
        except Empty:
            break
        if reply is None or monotonic() >= deadline:
            break
        name, data = reply
        observed += 1
        if data is not None:
            files[name] = data

    if phase == "prepare":
        if files.get("ready.json") != _ready(workspace, attempt, digest):
            return Evidence(False, "indeterminate", files)
        return Evidence(True, "passed", files)
    return _evaluate(files, observed == len(names))
