"""Collect the reference workload's evidence independently of command exit."""

import json
from dataclasses import dataclass
from pathlib import PurePath, PureWindowsPath
from queue import Empty, SimpleQueue
from threading import Thread
from time import monotonic
from typing import TYPE_CHECKING
from uuid import UUID

from remote_agent import Client, RemoteAgentError

# The plugin installs workload_sdk as a top-level module. Mypy checks the
# same source under that name because reference is a script directory.
if TYPE_CHECKING:
    from workload_sdk import decode_result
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


def _passed(files: dict[str, bytes]) -> bool:
    a = decode_result(files["operations/A/result.json"], "A", "duration", 3000)
    b = decode_result(files["operations/B/result.json"], "B", "timeout", 30000)
    c = decode_result(files["operations/C/result.json"], "C", "timeout", 5000)
    token = files["operations/challenge"]
    # A's child deliberately resists termination. Neither sibling nor
    # continuation should need a forced stop on ordinary exit.
    return (
        a.passed
        and a.forced
        and b.passed
        and not b.forced
        and c.passed
        and not c.forced
        and UUID(bytes=token).version == 4
        and files["operations/toolB.reply"] == files["operations/childB.reply"] == token
    )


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
            "operations/A/result.json",
            "operations/B/result.json",
            "operations/C/result.json",
            "operations/challenge",
            "operations/toolB.reply",
            "operations/childB.reply",
        )
    )
    replies: SimpleQueue[tuple[str, bytes] | None] = SimpleQueue()

    def read() -> None:
        for name in names:
            if monotonic() >= deadline:
                break
            try:
                with client.files.read(str(workspace / name)) as source:
                    if source.end_offset <= 4096:
                        data = b"".join(source)
                        if len(data) == source.end_offset:
                            replies.put((name, data))
            except RemoteAgentError:
                continue
        replies.put(None)

    # A stalled stream can outlive the budget. Only the caller retains files.
    files: dict[str, bytes] = {}
    unknown = Evidence(False, "indeterminate", files)
    Thread(target=read, daemon=True).start()
    try:
        while reply := replies.get(timeout=max(0, deadline - monotonic())):
            if monotonic() >= deadline:
                return unknown
            name, data = reply
            files[name] = data
    except Empty:
        return unknown
    if len(files) != len(names) or monotonic() >= deadline:
        return unknown
    if phase == "prepare":
        if files["ready.json"] != _ready(workspace, attempt, digest):
            return unknown
        return Evidence(True, "passed", files)
    try:
        passed = _passed(files)
    except ValueError, RecursionError:
        return unknown
    return Evidence(True, "passed" if passed else "failed", files)
