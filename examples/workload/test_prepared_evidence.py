"""Exercise the reference driver's bounded evidence collection."""

import json
from collections.abc import Callable
from pathlib import PurePath, PurePosixPath, PureWindowsPath
from threading import Event
from unittest.mock import MagicMock, Mock
from uuid import uuid4

import pytest

from prepared_evidence import collect
from remote_agent import AgentError, TransportError

_LINUX = PurePosixPath("/attempt")
_WINDOWS = PureWindowsPath(r"C:\attempt")
_DIGEST = "a" * 64


def _client(files: dict[str, bytes], root: PurePath = _LINUX) -> Mock:
    def read(path: str) -> MagicMock:
        name = root.__class__(path).relative_to(root).as_posix()
        if name not in files:
            raise TransportError("unavailable")
        data = files[name]
        stream = MagicMock(end_offset=len(data))
        stream.__enter__.return_value = stream
        stream.__iter__.return_value = [data[:5], data[5:]]
        return stream

    def stat(path: str) -> None:
        if root.__class__(path).relative_to(root).as_posix() not in files:
            raise AgentError(404, "file_not_found", "absent")

    client = Mock()
    client.files.stat.side_effect = stat
    client.files.read.side_effect = read
    return client


@pytest.mark.parametrize("root", [_WINDOWS, _LINUX])
def test_ready(root: PurePath) -> None:
    """Require exact platform, identity and encoding before admitting run."""
    interpreter = "Scripts/python.exe" if root == _WINDOWS else "bin/python"
    raw = (
        f'{{"version":1,"attempt_id":"test","manifest_sha256":"{_DIGEST}",'
        f'"interpreter":"project/.venv/{interpreter}","entry":"project/plugin.py"}}\n'
    ).encode()
    files = {"ready.json": raw}
    client = _client(files, root)
    assert collect(client, root, "prepare", "test", _DIGEST, 1).verdict == "passed"
    for bad in (
        raw + b" ",
        raw.replace(b"test", b"other"),
        raw.replace(b"aaa", b"bbb"),
        raw.replace(interpreter.encode(), b"bad"),
    ):
        files["ready.json"] = bad
        assert not collect(client, root, "prepare", "test", _DIGEST, 1).complete


@pytest.fixture
def records() -> dict[str, bytes]:
    """Provide the sample's operation reports and fresh sibling replies."""
    token = uuid4().bytes
    files = {
        "operations/" + name: token
        for name in ("challenge", "toolB.reply", "childB.reply")
    }
    for op, limit in zip("ABC", (3000, 30000, 5000), strict=True):
        files[f"operations/{op}/result.json"] = json.dumps(
            {
                "version": 1,
                "id": op,
                "mode": "duration" if op == "A" else "timeout",
                "limit_ms": limit,
                "reason": "duration" if op == "A" else "exit",
                "exit_code": None if op == "A" else 0,
                "forced": op == "A",
                "cleanup": "confirmed",
            }
        ).encode()
    return files


@pytest.mark.parametrize("root", [_WINDOWS, _LINUX])
def test_run(records: dict[str, bytes], root: PurePath) -> None:
    """Distinguish a recorded failure from a missing record."""
    client = _client(records, root)
    result = collect(client, root, "run", "test", _DIGEST, 1)
    assert result.complete and result.verdict == "passed"
    records["operations/C/result.json"] = records["operations/C/result.json"].replace(
        b'"exit_code": 0', b'"exit_code": 1'
    )
    result = collect(client, root, "run", "test", _DIGEST, 1)
    assert result.complete and result.verdict == "failed"


@pytest.mark.parametrize(
    "bad",
    [
        b'{"version":1,',
        b'{"id":"A",',
        b"[" * 1200,
        b" " * 4096,
        b"\xff",
    ],
)
def test_invalid(records: dict[str, bytes], bad: bytes) -> None:
    """Malformed, duplicate and oversized reports cannot attest drain."""
    path = "operations/A/result.json"
    records[path] = bad + records[path].removeprefix(
        b"{" if bad.endswith(b",") else b""
    )
    result = collect(_client(records), _LINUX, "run", "test", _DIGEST, 1)
    assert not result.complete and result.verdict == "indeterminate"
    assert "operations/C/result.json" in result.files


@pytest.mark.parametrize(
    "name", ["childB.reply", "toolB.reply", "challenge", "A/result.json"]
)
def test_mismatch(records: dict[str, bytes], name: str) -> None:
    """Reject a different sibling challenge or operation identity."""
    path = "operations/" + name
    records[path] = (
        records["operations/B/result.json"] if "json" in name else uuid4().bytes
    )
    result = collect(_client(records), _LINUX, "run", "test", _DIGEST, 1)
    assert result.verdict != "passed"
    del records[path]
    assert not collect(_client(records), _LINUX, "run", "test", _DIGEST, 1).complete


@pytest.mark.parametrize("early", [False, True])
def test_blocked(records: dict[str, bytes], early: bool) -> None:
    """A blocked read cannot hold the caller or change returned evidence."""
    if early:
        _early_exit(records)
    client = _client(records)
    read: Callable[[str], MagicMock] = client.files.read.side_effect
    release = Event()

    def block(path: str) -> MagicMock:
        if path.endswith("childB.reply"):
            assert release.wait(5)
        return read(path)

    client.files.read.side_effect = block
    try:
        result = collect(client, _LINUX, "run", "test", _DIGEST, 0.2)
        assert not result.complete
        assert result.verdict == ("failed" if early else "indeterminate")
        assert "operations/A/result.json" in result.files
        assert "operations/childB.reply" not in result.files
    finally:
        release.set()


@pytest.mark.parametrize("op", ["A", "B", "C"])
def test_unexpected_force(records: dict[str, bytes], op: str) -> None:
    """Only the deliberately resistant operation should require force."""
    path = f"operations/{op}/result.json"
    record = json.loads(records[path])
    record["forced"] = not record["forced"]
    records[path] = json.dumps(record).encode()
    result = collect(_client(records), _LINUX, "run", "test", _DIGEST, 1)
    assert result.complete and result.verdict == "failed"


def _early_exit(records: dict[str, bytes]) -> None:
    path = "operations/A/result.json"
    record = json.loads(records[path])
    record.update(reason="exit", exit_code=0, forced=False)
    records[path] = json.dumps(record).encode()


def test_early_exit(records: dict[str, bytes]) -> None:
    """A failed duration prevents continuation, so C has no report."""
    _early_exit(records)
    del records["operations/C/result.json"]
    records["operations/B/result.json"] = b"{"
    result = collect(_client(records), _LINUX, "run", "test", _DIGEST, 1)
    assert not result.complete and result.verdict == "failed"


@pytest.mark.parametrize("role", ["toolB", "childB"])
def test_stopped_sibling(records: dict[str, bytes], role: str) -> None:
    """A stop after the plugin's challenge still fails the test."""
    records[f"operations/{role}.term"] = b""
    for missing in (False, True):
        if missing:
            del records["operations/C/result.json"]
        result = collect(_client(records), _LINUX, "run", "test", _DIGEST, 1)
        assert result.complete != missing
        assert result.verdict == "failed"


@pytest.mark.parametrize(
    "error",
    [
        TransportError("lost"),
        AgentError(404, "unknown", "unknown"),
        AgentError(500, "file_not_found", "unknown"),
    ],
)
def test_unknown_marker(records: dict[str, bytes], error: Exception) -> None:
    """Only a specific missing file error proves marker absence."""
    client = _client(records)
    client.files.stat.side_effect = error
    result = collect(client, _LINUX, "run", "test", _DIGEST, 1)
    assert not result.complete and result.verdict == "indeterminate"
