"""Demonstrate a duration-limited operation alongside a continuing service."""

import asyncio
import os
import sys
import uuid
from pathlib import Path

import sample_dependency
from workload_sdk import Operations


async def main(binary: Path, root: Path, budget_ms: int) -> None:
    """Continue only after A has drained and both members of B still respond."""
    sdk = Operations(binary, root, budget_ms)
    sample_dependency.publish(root / "plugin.pid", str(os.getpid()).encode())

    def command(op: str) -> list[str]:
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
        a = await sdk.execute("A", command("A"), mode="duration", limit_ms=3000)
        if not a.passed or not (root / "childA.pid").exists():
            raise RuntimeError("duration test failed")

        # Publish a fresh challenge after A completes. PID existence alone
        # cannot distinguish a working sibling from a stalled one.
        token = uuid.uuid4().bytes
        sample_dependency.publish(root / "challenge", token)
        async with asyncio.timeout(5):
            for role in ("toolB", "childB"):
                reply = root / f"{role}.reply"
                while not reply.exists() or reply.read_bytes() != token:
                    await asyncio.sleep(0.02)
                if (root / f"{role}.term").exists():
                    raise RuntimeError("B interrupted")
        (root / "continue").touch()
        c = await sdk.execute("C", command("C"), mode="timeout", limit_ms=5000)
        if not c.passed:
            raise RuntimeError("continuation failed")
        (root / "finish").touch()
    if not b.result().passed:
        raise RuntimeError("sibling failed")


if __name__ == "__main__":
    exe, operations, budget = sys.argv[1:]
    asyncio.run(main(Path(exe), Path(operations), int(budget)))
