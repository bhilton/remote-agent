"""Call one contained workload exec per operation from a trusted plugin."""

import asyncio
import json
import re
import time
from collections.abc import Sequence
from dataclasses import dataclass
from pathlib import Path
from typing import Literal

type Mode = Literal["duration", "timeout"]


@dataclass(frozen=True)
class Result:
    """A verified operation outcome. Supervisor or cleanup failures raise instead."""

    mode: Mode
    reason: str
    exit_code: int | None
    forced: bool

    @property
    def passed(self) -> bool:
        """Apply the sample policy only after the supervisor has proved drain."""
        if self.mode == "duration":
            return self.reason == "duration"
        return self.reason == "exit" and self.exit_code == 0


def _unique(pairs: list[tuple[str, object]]) -> dict[str, object]:
    fields = dict(pairs)
    if len(fields) != len(pairs):
        raise ValueError("duplicate operation result field")
    return fields


def _read(path: Path, operation: str, mode: Mode, limit_ms: int) -> Result:
    with path.open("rb") as stream:
        raw = stream.read(4097)
    return decode_result(raw, operation, mode, limit_ms)


def decode_result(raw: bytes, operation: str, mode: Mode, limit_ms: int) -> Result:
    """Verify one report against the requested operation and its cleanup policy."""
    if len(raw) > 4096:
        raise ValueError("oversized operation result")
    data = json.loads(raw.decode("utf-8"), object_pairs_hook=_unique)
    if not isinstance(data, dict) or data.keys() != {
        "version",
        "id",
        "mode",
        "limit_ms",
        "reason",
        "exit_code",
        "forced",
        "cleanup",
    }:
        raise ValueError("unexpected operation result fields")
    code = data["exit_code"]
    if (
        type(data["version"]) is not int
        or data["version"] != 1
        or data["id"] != operation
        or data["mode"] != mode
        or type(data["limit_ms"]) is not int
        or data["limit_ms"] != limit_ms
        or data["reason"] not in ("exit", "uncertain", mode)
        or (code is not None and type(code) is not int)
        or type(data["forced"]) is not bool
        or data["cleanup"] != "confirmed"
    ):
        raise ValueError("invalid or unconfirmed operation result")
    return Result(mode, data["reason"], code, data["forced"])


class Operations:
    """Share one attempt budget and admission decision across concurrent calls."""

    def __init__(self, binary: Path, results: Path, budget_ms: int) -> None:
        if not binary.is_absolute() or not results.is_absolute() or budget_ms <= 0:
            raise ValueError("expected absolute paths and positive budget")
        self._binary = binary
        self._results = results
        self._deadline = time.monotonic() + budget_ms / 1000
        self._failed = False
        self._used: set[str] = set()

    async def execute(
        self, operation: str, argv: Sequence[str], *, mode: Mode, limit_ms: int
    ) -> Result:
        """Launch a supervised tool, failing the attempt on missing proof of cleanup."""
        if self._failed:
            raise RuntimeError("attempt already failed")
        try:
            if (
                not re.fullmatch(r"[A-Za-z0-9_-]{1,64}", operation)
                or operation in self._used
                or isinstance(argv, str)
                or not argv
                or not Path(argv[0]).is_absolute()
                or mode not in ("duration", "timeout")
                or type(limit_ms) is not int
                or not 1 <= limit_ms <= 86_400_000
            ):
                raise ValueError("invalid or repeated operation")
            self._used.add(operation)
            # Include launch, grace and drain without depending on exec's timer.
            remaining = min(self._deadline - time.monotonic(), limit_ms / 1000 + 8)
            if remaining <= 0:
                raise TimeoutError("attempt budget exhausted")
            async with asyncio.timeout(remaining):
                proc = await asyncio.create_subprocess_exec(
                    self._binary,
                    "exec",
                    "--results",
                    self._results,
                    # A separate value starting with '-' would be parsed as a flag.
                    f"--id={operation}",
                    "--mode",
                    mode,
                    "--limit-ms",
                    str(limit_ms),
                    "--",
                    *argv,
                )
                status = await proc.wait()
                if status != 0 or self._failed:
                    raise RuntimeError(
                        f"cannot accept {operation} (exec exit {status})"
                    )
                return _read(
                    self._results / operation / "result.json", operation, mode, limit_ms
                )
        except BaseException:
            # Even cancellation can leave a live tree. Run owns the entire attempt
            # and will stop outstanding supervisors when the plugin fails.
            self._failed = True
            raise
