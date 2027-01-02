"""Demonstrate a duration-limited operation alongside a continuing service."""

import asyncio
import json
import os
import sys
import time
import uuid
from pathlib import Path

import sample_dependency
from workload_sdk import Operations

MODE = "duration"


async def main(binary: Path, root: Path, budget_ms: int) -> None:
    """Continue only after A has drained and both members of B still respond."""
    sdk = Operations(binary, root, budget_ms)
    sample_dependency.publish(root / "plugin.pid", str(os.getpid()).encode())

    attempt = json.loads((root.parent / "ready.json").read_bytes())["attempt_id"]
    sequence = 0

    def emit(kind, detail):
        nonlocal sequence
        sequence += 1
        with (root.parent / "events.jsonl").open("ab") as stream:
            stream.write(json.dumps([attempt, sequence, kind, detail]).encode() + b"\n")

    def command(op: str) -> list[str]:
        if op == "C":
            code = """import pathlib,sys,uuid,sample_dependency
root=pathlib.Path(sys.argv[1])
(root / str(uuid.uuid4())).with_suffix('.entry').touch(exist_ok=False)
sample_dependency.tool(root,'C')"""
            return [sys.executable, "-I", "-c", code, str(root)]
        return sample_dependency.command(root, op)

    async with asyncio.TaskGroup() as group:
        b = group.create_task(
            sdk.execute("B", command("B"), mode="timeout", limit_ms=30000)
        )
        async with asyncio.timeout(10):
            while not all(
                (root / f"{role}.pid").exists() for role in ("toolB", "childB")
            ):
                await asyncio.sleep(0.02)
        emit("progress", "service active")
        # No callback or observer can authorize launch. A fixed delay gives the observer a window.
        await asyncio.sleep(1.5)
        sample_dependency.publish(root / "launch", str(time.monotonic_ns()).encode())
        pending = group.create_task(
            sdk.execute("A", command("A"), mode=MODE, limit_ms=4500)
        )
        async with asyncio.timeout(8):
            while not all(
                (root / f"{role}A.pid").exists() for role in ("tool", "child")
            ):
                await asyncio.sleep(0.02)
        emit("progress", "both active")
        a = await pending
        if a.reason != MODE or a.passed != (MODE == "duration"):
            raise RuntimeError("unexpected tool result")
        emit("progress" if a.passed else "failure", a.reason)
        # Publish a fresh challenge after A completes. PID existence alone
        # cannot distinguish a working sibling from a stalled one.
        token = uuid.uuid4().bytes
        sample_dependency.publish(root / "challenge", token)
        async with asyncio.timeout(5):
            for role in ("toolB", "childB"):
                reply = root / f"{role}.reply"
                while sample_dependency.read_marker(reply) != token:
                    await asyncio.sleep(0.02)
                if (root / f"{role}.term").exists():
                    raise RuntimeError("B interrupted")
        await asyncio.sleep(0.4)
        (root / "continue").touch()
        c = await sdk.execute("C", command("C"), mode="timeout", limit_ms=5000)
        if not c.passed:
            raise RuntimeError("continuation failed")
        emit("progress", "diagnostic complete")
        (root / "finish").touch()
    if not b.result().passed or any(
        (root / f"{role}.term").exists() for role in ("toolB", "childB")
    ):
        raise RuntimeError("sibling failed")
    emit("terminal", "passed" if a.passed else "failed")
    if not a.passed:
        raise SystemExit(1)


if __name__ == "__main__":
    exe, operations, budget = sys.argv[1:]
    asyncio.run(main(Path(exe), Path(operations), int(budget)))
