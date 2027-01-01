"""Exercise operation evidence and admission without relying on host containment."""

import asyncio
import json
import sys
from pathlib import Path
from unittest.mock import AsyncMock

import pytest
from workload_sdk import Operations, Result

_RECORD = {
    "version": 1,
    "id": "A",
    "mode": "duration",
    "limit_ms": 1,
    "reason": "duration",
    "exit_code": None,
    "forced": True,
    "cleanup": "confirmed",
}
_VALID = json.dumps(_RECORD).encode()
_TOOL = [sys.executable, "--flag", "argument with spaces"]


def _supervisor(monkeypatch: pytest.MonkeyPatch, status: int = 0) -> AsyncMock:
    proc = AsyncMock()
    proc.wait.return_value = status
    start = AsyncMock(return_value=proc)
    monkeypatch.setattr(asyncio, "create_subprocess_exec", start)
    return start


def _publish(root: Path, data: bytes) -> None:
    (root / "A").mkdir()
    (root / "A" / "result.json").write_bytes(data)


@pytest.mark.parametrize("operation", ["A", "-probe", "--help"])
def test_verified_duration(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch, operation: str
) -> None:
    """Accept exactly the byte limit and preserve each argument unchanged."""
    start = _supervisor(monkeypatch)
    folder = tmp_path / operation
    folder.mkdir()
    raw = json.dumps(dict(_RECORD, id=operation)).encode()
    (folder / "result.json").write_bytes(raw.ljust(4096))
    sdk = Operations(Path(sys.executable), tmp_path, 5000)
    result = asyncio.run(sdk.execute(operation, _TOOL, mode="duration", limit_ms=1))
    assert result == Result("duration", "duration", None, forced=True)
    assert result.passed
    start.assert_awaited_once_with(
        Path(sys.executable),
        "exec",
        "--results",
        tmp_path,
        f"--id={operation}",
        "--mode",
        "duration",
        "--limit-ms",
        "1",
        "--",
        *_TOOL,
    )
    with pytest.raises(ValueError, match="repeated"):
        asyncio.run(sdk.execute(operation, _TOOL, mode="duration", limit_ms=1))
    assert start.await_count == 1


@pytest.mark.parametrize(
    "data",
    [
        None,
        b"{",
        b"[]",
        b"{}",
        _VALID + _VALID,
        _VALID.ljust(4097),
        b'{"id":"A",' + _VALID[1:],
        *[
            json.dumps(_RECORD | {name: value}).encode()
            for name, value in [
                ("extra", 0),
                ("version", True),
                ("version", 2),
                ("id", "B"),
                ("mode", "timeout"),
                ("limit_ms", True),
                ("limit_ms", 2),
                ("reason", "timeout"),
                ("exit_code", False),
                ("forced", 1),
                ("cleanup", "unconfirmed"),
            ]
        ],
    ],
    ids=lambda data: "oversized" if data and len(data) > 4096 else None,
)
def test_bad_evidence_is_fatal(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch, data: bytes | None
) -> None:
    """Catching a read error cannot restore admission to a failed attempt."""
    start = _supervisor(monkeypatch)
    if data is not None:
        _publish(tmp_path, data)
    sdk = Operations(Path(sys.executable), tmp_path, 5000)
    with pytest.raises((OSError, ValueError)):
        asyncio.run(sdk.execute("A", _TOOL, mode="duration", limit_ms=1))
    with pytest.raises(RuntimeError, match="attempt already failed"):
        asyncio.run(sdk.execute("C", _TOOL, mode="timeout", limit_ms=1))
    assert start.await_count == 1


def test_exec_crash(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    """An apparently complete record cannot override abnormal supervisor exit."""
    _supervisor(monkeypatch, -9)
    _publish(tmp_path, _VALID)
    sdk = Operations(Path(sys.executable), tmp_path, 5000)
    with pytest.raises(RuntimeError, match="exec exit -9"):
        asyncio.run(sdk.execute("A", _TOOL, mode="duration", limit_ms=1))


def test_stalled_supervisors(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    """Bound the SDK wait independently of supervisors that never return."""
    start = _supervisor(monkeypatch)
    start.return_value.wait.side_effect = asyncio.Event().wait

    async def attempt() -> None:
        sdk = Operations(Path(sys.executable), tmp_path, 100)
        async with asyncio.timeout(2):
            with pytest.raises(ExceptionGroup) as failure:
                async with asyncio.TaskGroup() as group:
                    for op in ("B", "A"):
                        group.create_task(
                            sdk.execute(op, _TOOL, mode="timeout", limit_ms=30000)
                        )
            assert any(isinstance(e, TimeoutError) for e in failure.value.exceptions)
            with pytest.raises(RuntimeError, match="attempt already failed"):
                await sdk.execute("C", _TOOL, mode="timeout", limit_ms=1)

    asyncio.run(attempt())
    assert start.await_count == 2


def test_policy() -> None:
    """A zero exit alone cannot satisfy a duration or excuse a timeout."""
    assert not Result("duration", "exit", 0, False).passed
    assert not Result("timeout", "timeout", 0, False).passed
    assert not Result("duration", "uncertain", 0, False).passed
    assert not Result("timeout", "exit", 1, False).passed
    assert Result("timeout", "exit", 0, False).passed


def test_command_string(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    """A string is a sequence but must never be split into argv characters."""
    start = _supervisor(monkeypatch)
    sdk = Operations(Path(sys.executable), tmp_path, 5000)
    with pytest.raises(ValueError, match="invalid"):
        asyncio.run(sdk.execute("A", sys.executable, mode="timeout", limit_ms=10))
    start.assert_not_awaited()
